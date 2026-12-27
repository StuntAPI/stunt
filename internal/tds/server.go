// Package tds provides the local SQL wire endpoint used by the Fabric-style adapter.
package tds

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

type Server struct {
	TLSConfig       *tls.Config
	Plaintext       bool
	Authenticate    func(string) error
	ResolveDatabase func(string) (string, error)
	DB              *sql.DB
	mu              sync.Mutex
	conns           map[net.Conn]struct{}
	closed          bool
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
	if login.Database == "" || s.ResolveDatabase == nil {
		return s.reject(conn, "a known warehouse database is required")
	}
	catalog, err := s.ResolveDatabase(login.Database)
	if err != nil || catalog == "" {
		return s.reject(conn, "login failed: unknown warehouse")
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
			return WriteMessage(conn, PktTabular, concat(errorToken(50000, "expected a SQL batch"), done(2, 0)))
		}
		// An open socket must not retain access after token expiry, deletion
		// or replacement by another warehouse with the same display name.
		current, err := s.ResolveDatabase(catalog)
		if err != nil || current != catalog || s.Authenticate(login.FedAuthToken) != nil {
			return s.reject(conn, "warehouse access expired")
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
	// The accepted grammar projects only literals, so a successful query
	// must yield exactly one row. Derive wire types from evaluated values.
	if !rows.Next() || rows.Scan(dest...) != nil || rows.Next() || rows.Err() != nil {
		return concat(errorToken(50000, "expected one literal row"), done(2, 0))
	}
	metadata := binary.LittleEndian.AppendUint16([]byte{0x81}, uint16(len(cols)))
	row := []byte{0xd1}
	for i, name := range cols {
		label := str2ucs2(name)
		if len(label) > 256 {
			return concat(errorToken(50000, "column name is too long"), done(2, 0))
		}
		metadata = binary.LittleEndian.AppendUint32(metadata, 0) // UserType
		flags := uint16(0)
		if values[i] == nil {
			flags = 1
		}
		metadata = binary.LittleEndian.AppendUint16(metadata, flags)
		switch value := values[i].(type) {
		case int64:
			if value >= math.MinInt32 && value <= math.MaxInt32 {
				metadata = append(metadata, 0x38) // INT4
				row = binary.LittleEndian.AppendUint32(row, uint32(value))
			} else {
				metadata = append(metadata, 0x7f) // INT8
				row = binary.LittleEndian.AppendUint64(row, uint64(value))
			}
		case float64:
			metadata = append(metadata, 0x3e) // FLT8
			row = binary.LittleEndian.AppendUint64(row, math.Float64bits(value))
		case nil:
			metadata = append(metadata, 0x26, 4) // nullable INT
			row = append(row, 0)
		case string:
			encoded := str2ucs2(value)
			if len(encoded) > 8000 {
				return concat(errorToken(50000, "value exceeds NVARCHAR(4000)"), done(2, 0))
			}
			metadata = append(metadata, 0xe7)
			metadata = binary.LittleEndian.AppendUint16(metadata, 8000)
			metadata = append(metadata, defaultCollation...)
			row = binary.LittleEndian.AppendUint16(row, uint16(len(encoded)))
			row = append(row, encoded...)
		default:
			return concat(errorToken(50000, "unsupported literal type"), done(2, 0))
		}
		metadata = append(metadata, byte(len(label)/2))
		metadata = append(metadata, label...)
	}
	return concat(metadata, row, done(0x10, 1))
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
