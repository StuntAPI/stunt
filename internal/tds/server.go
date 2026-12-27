// Package tds provides the local SQL wire endpoint used by the Fabric-style adapter.
package tds

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type Server struct {
	TLSConfig         *tls.Config
	Plaintext         bool
	Authenticate      func(string) error
	AuthorizeDatabase func(string) error
	DB                *sql.DB
	mu                sync.Mutex
	conns             map[net.Conn]struct{}
	closed            bool
}

var selectLiteral = regexp.MustCompile(`(?i)^select\s+(?:(?:[-+]?\d+(?:\.\d+)?|'(?:[^']|'')*'|NULL|TRUE|FALSE)(?:\s+AS\s+[A-Za-z_][A-Za-z0-9_]*)?)(?:\s*,\s*(?:[-+]?\d+(?:\.\d+)?|'(?:[^']|'')*'|NULL|TRUE|FALSE)(?:\s+AS\s+[A-Za-z_][A-Za-z0-9_]*)?)*\s*$`)

func (s *Server) Serve(l net.Listener) error {
	if !s.Plaintext && s.TLSConfig == nil {
		return errors.New("TDS TLS configuration is required")
	}
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return net.ErrClosed
		}
		if s.conns == nil {
			s.conns = make(map[net.Conn]struct{})
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		go func() {
			defer conn.Close()
			defer func() { s.mu.Lock(); delete(s.conns, conn); s.mu.Unlock() }()
			_ = s.handle(conn)
		}()
	}
}

func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for conn := range s.conns {
		_ = conn.Close()
	}
}

func (s *Server) handle(conn net.Conn) error {
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	typ, prelogin, err := ReadMessage(conn)
	if err != nil || typ != PktPreLogin {
		return err
	}
	request, err := ParsePreLogin(prelogin)
	if err != nil {
		return err
	}
	// Secure mode refuses clients that explicitly negotiate plaintext. The
	// separately bound plaintext listener rejects encryption-required clients.
	if !s.Plaintext && request.Encryption == EncryptNotSup {
		_ = WriteMessage(conn, PktTabular, serverPreLogin(EncryptReq))
		return errors.New("TDS encryption is required on this listener")
	}
	if s.Plaintext && (request.Encryption == EncryptOn || request.Encryption == EncryptReq) {
		_ = WriteMessage(conn, PktTabular, serverPreLogin(EncryptNotSup))
		return errors.New("this local listener is plaintext-only")
	}
	enc := EncryptOn
	if s.Plaintext {
		enc = EncryptNotSup
	}
	if err := WriteMessage(conn, PktTabular, serverPreLogin(enc)); err != nil {
		return err
	}
	if !s.Plaintext {
		hc := &handshakeConn{Conn: conn, framed: true}
		tc := tls.Server(hc, s.TLSConfig)
		if err := tc.Handshake(); err != nil {
			return fmt.Errorf("TDS TLS handshake: %w", err)
		}
		// TDS wraps TLS records only during the handshake. The TLS session then
		// continues over the raw socket with ordinary TDS messages inside TLS.
		hc.framed = false
		conn = tc
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	typ, data, err := ReadMessage(conn)
	if err != nil {
		return err
	}
	if typ != PktLogin7 {
		return fmt.Errorf("expected LOGIN7, got %#x", typ)
	}
	login, err := ParseLogin7(data)
	if err != nil {
		return err
	}
	if login.FedAuthToken == "" || s.Authenticate == nil {
		return s.reject(conn, "a validated local Entra token is required")
	}
	if err := s.Authenticate(login.FedAuthToken); err != nil {
		return s.reject(conn, "login failed: "+err.Error())
	}
	if login.Database == "" || s.AuthorizeDatabase == nil {
		return s.reject(conn, "a known warehouse database is required")
	}
	if err := s.AuthorizeDatabase(login.Database); err != nil {
		return s.reject(conn, err.Error())
	}
	if err := WriteMessage(conn, PktTabular, concat(loginEnv(login.Database), loginAck(), fedAuthAck(), done(0, 0))); err != nil {
		return err
	}
	for {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		typ, data, err := ReadMessage(conn)
		if err != nil {
			return nil
		}
		if typ == PktAttention {
			if err := WriteMessage(conn, PktTabular, done(0x20, 0)); err != nil {
				return err
			}
			continue
		}
		if typ != PktSQLBatch {
			continue
		}
		query := sqlBatchQuery(data)
		response := s.runQuery(query)
		if err := WriteMessage(conn, PktTabular, response); err != nil {
			return err
		}
	}
}

// handshakeConn frames TLS handshake records in TDS PRELOGIN packets. The SQL
// driver switches to raw TLS records after completing the handshake.
type handshakeConn struct {
	net.Conn
	framed    bool
	remaining []byte
}

func (c *handshakeConn) Read(p []byte) (int, error) {
	if len(c.remaining) > 0 {
		n := copy(p, c.remaining)
		c.remaining = c.remaining[n:]
		return n, nil
	}
	if !c.framed {
		return c.Conn.Read(p)
	}
	if len(c.remaining) == 0 {
		typ, b, err := ReadMessage(c.Conn)
		if err != nil {
			return 0, err
		}
		if typ != PktPreLogin {
			return 0, fmt.Errorf("TLS handshake record arrived in TDS packet %#x", typ)
		}
		c.remaining = b
	}
	n := copy(p, c.remaining)
	c.remaining = c.remaining[n:]
	return n, nil
}
func (c *handshakeConn) Write(p []byte) (int, error) {
	if !c.framed {
		return c.Conn.Write(p)
	}
	if err := WriteMessage(c.Conn, PktPreLogin, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func serverPreLogin(encryption byte) []byte {
	return buildPreLogin([]preLoginOption{{plVersion, serverVersion}, {plEncryption, []byte{encryption}}, {plInstOpt, []byte{0}}, {plFedAuthReq, []byte{1}}})
}

func (s *Server) reject(conn net.Conn, message string) error {
	return WriteMessage(conn, PktTabular, concat(errorToken(18456, message), done(2, 0)))
}

func sqlBatchQuery(data []byte) string {
	if len(data) >= 4 {
		n := int(binary.LittleEndian.Uint32(data))
		if n >= 4 && n <= len(data) {
			data = data[n:]
		}
	}
	return ucs2(data)
}

func (s *Server) runQuery(query string) []byte {
	if s.DB == nil {
		return concat(errorToken(50000, "SQL backend is unavailable"), done(2, 0))
	}
	query = strings.TrimSpace(query)
	if len(query) > 4096 || !selectLiteral.MatchString(query) {
		return concat(errorToken(50000, "only one read-only SELECT statement is supported"), done(2, 0))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rows, err := s.DB.QueryContext(ctx, query)
	if err != nil {
		return concat(errorToken(50000, "query failed"), done(2, 0))
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return concat(errorToken(50000, "query result metadata failed"), done(2, 0))
	}
	if len(cols) > 128 {
		return concat(errorToken(50000, "query returned too many columns"), done(2, 0))
	}
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	for i := range values {
		dest[i] = &values[i]
	}
	out := []byte{0x81}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(cols)))
	for _, name := range cols {
		if len([]rune(name)) > 128 {
			return concat(errorToken(50000, "column name is too long"), done(2, 0))
		}
		out = binary.LittleEndian.AppendUint32(out, 0)
		out = binary.LittleEndian.AppendUint16(out, 1)
		out = append(out, 0xE7)
		out = binary.LittleEndian.AppendUint16(out, 8000)
		out = append(out, defaultCollation...)
		u := str2ucs2(name)
		out = append(out, byte(len(u)/2))
		out = append(out, u...)
	}
	count := uint64(0)
	for rows.Next() {
		if count >= 1000 {
			return concat(errorToken(50000, "query returned more than 1000 rows"), done(2, count))
		}
		if err := rows.Scan(dest...); err != nil {
			return concat(errorToken(50000, "query result decoding failed"), done(2, count))
		}
		out = append(out, 0xD1)
		for _, v := range values {
			if v == nil {
				out = binary.LittleEndian.AppendUint16(out, 0xffff)
				continue
			}
			var text string
			if b, ok := v.([]byte); ok {
				text = string(b)
			} else {
				text = fmt.Sprint(v)
			}
			u := str2ucs2(text)
			if len(u) > 8000 {
				return concat(errorToken(50000, "a result value exceeds 4000 characters"), done(2, count))
			}
			out = binary.LittleEndian.AppendUint16(out, uint16(len(u)))
			out = append(out, u...)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return concat(errorToken(50000, "query execution failed"), done(2, count))
	}
	return append(out, done(0x10, count)...)
}

func str2ucs2(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, r := range u {
		binary.LittleEndian.PutUint16(b[i*2:], r)
	}
	return b
}
func concat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
func done(status uint16, count uint64) []byte {
	out := []byte{0xfd}
	out = binary.LittleEndian.AppendUint16(out, status)
	out = binary.LittleEndian.AppendUint16(out, 0)
	return binary.LittleEndian.AppendUint64(out, count)
}
func loginAck() []byte {
	name := str2ucs2("stunt-fabric")
	body := []byte{1, 0x74, 0, 0, 4, byte(len(name) / 2)}
	body = append(body, name...)
	body = append(body, 0, 0, 0, 16)
	out := []byte{0xad}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(body)))
	return append(out, body...)
}
func fedAuthAck() []byte { return []byte{0xae, 2, 0, 0, 0, 0, 0xff} }
func loginEnv(database string) []byte {
	if database == "" {
		database = "Sales"
	}
	return concat(envChange(1, database, "master"), envBytes(7, defaultCollation), envChange(2, "us_english", ""), envChange(4, "4096", "4096"))
}
func envBytes(kind byte, value []byte) []byte {
	body := []byte{kind, byte(len(value))}
	body = append(body, value...)
	body = append(body, 0)
	out := []byte{0xe3}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(body)))
	return append(out, body...)
}
func envChange(t byte, newVal, oldVal string) []byte {
	nv, ov := str2ucs2(newVal), str2ucs2(oldVal)
	body := []byte{t, byte(len(nv) / 2)}
	body = append(body, nv...)
	body = append(body, byte(len(ov)/2))
	body = append(body, ov...)
	out := []byte{0xe3}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(body)))
	return append(out, body...)
}
func errorToken(number uint32, msg string) []byte {
	m := str2ucs2(msg)
	srv := str2ucs2("stunt-fabric")
	b := binary.LittleEndian.AppendUint32(nil, number)
	b = append(b, 1, 14)
	b = binary.LittleEndian.AppendUint16(b, uint16(len(m)/2))
	b = append(b, m...)
	b = append(b, byte(len(srv)/2))
	b = append(b, srv...)
	b = append(b, 0, 0, 0, 0, 0)
	out := []byte{0xaa}
	out = binary.LittleEndian.AppendUint16(out, uint16(len(b)))
	return append(out, b...)
}

var defaultCollation = []byte{0x09, 0x04, 0xd0, 0x00, 0x34}
