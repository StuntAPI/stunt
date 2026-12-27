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
	// DBForDatabase returns a pool scoped to the resolved warehouse ID. It
	// takes precedence over DB, which remains for focused compatibility tests.
	DBForDatabase func(string) (*sql.DB, error)
	AllowWrites   bool
	mu            sync.Mutex
	conns         map[net.Conn]struct{}
	closed        bool
}

// safeStatement limits this simulator to a small SQL subset. The sidecar
// login must independently enforce database scope and allowed operations.
func safeStatement(query string, allowWrites bool) bool {
	if query == "" {
		return false
	}
	var words []string
	var token strings.Builder
	flush := func() {
		if token.Len() > 0 {
			words = append(words, strings.ToUpper(token.String()))
			token.Reset()
		}
	}
	quote := byte(0)
	for i := 0; i < len(query); i++ {
		c := query[i]
		if quote != 0 {
			if c == quote {
				if i+1 < len(query) && query[i+1] == quote {
					i++
					continue
				}
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			flush()
			quote = c
			words = append(words, "<QUOTED>")
			continue
		}
		if c == '[' {
			flush()
			quote = ']'
			words = append(words, "<QUOTED>")
			continue
		}
		if c == '-' && i+1 < len(query) && query[i+1] == '-' || c == '/' && i+1 < len(query) && query[i+1] == '*' {
			return false
		}
		if c == ';' {
			flush()
			if strings.TrimSpace(query[i+1:]) != "" {
				return false
			}
			continue
		}
		if strings.ContainsRune(".,()=+-*/<>", rune(c)) {
			flush()
			words = append(words, string(c))
			continue
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' {
			token.WriteByte(c)
			continue
		}
		flush()
	}
	if quote != 0 {
		return false
	}
	flush()
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "SELECT":
	case "INSERT", "UPDATE", "DELETE":
		if !allowWrites {
			return false
		}
	case "CREATE", "ALTER", "DROP":
		if !allowWrites || len(words) < 2 || words[1] != "TABLE" {
			return false
		}
	default:
		return false
	}
	// T-SQL accepts adjacent statements without a semicolon. Permit nested
	// reads and set operations but refuse extra top-level statement starts.
	for i, word := range words {
		switch word {
		case "ATTACH", "DETACH", "PRAGMA", "VACUUM", "USE", "EXEC", "EXECUTE",
			"OPENROWSET", "OPENDATASOURCE", "OPENQUERY", "BACKUP", "RESTORE",
			"TRIGGER", "VIRTUAL", "TEMP", "TEMPORARY", "LOAD_EXTENSION", "READFILE",
			"WRITEFILE", "SP_CONFIGURE", "XP_CMDSHELL", "DBCC", "DATABASE", "VIEW",
			"WAITFOR", "SHUTDOWN", "KILL", "RECONFIGURE", "RANDOMBLOB", "ZEROBLOB",
			"GRANT", "REVOKE", "DENY", "BEGIN", "COMMIT", "ROLLBACK", "MERGE",
			"TRUNCATE", "BULK", "DECLARE", "SAVE", "REPLACE", "REINDEX", "ANALYZE":
			return false
		case "INTO":
			if i != 1 || words[0] != "INSERT" {
				return false
			}
		case "SET":
			if words[0] != "UPDATE" {
				return false
			}
		case "CREATE", "ALTER", "DROP", "INSERT", "UPDATE", "DELETE":
			if i > 0 {
				return false
			}
		case "SELECT":
			if i == 0 {
				continue
			}
			switch words[i-1] {
			case "(", "UNION", "INTERSECT", "EXCEPT":
			case "ALL":
				if i < 2 || words[i-2] != "UNION" {
					return false
				}
			default:
				return false
			}
		case ".":
			// Allow schema.table and alias.column, but no database prefixes.
			if i > 0 && words[i-1] == "." || i > 1 && words[i-2] == "." {
				return false
			}
		}
	}
	return true
}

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
	if s.DBForDatabase != nil {
		db, err := s.DBForDatabase(catalog)
		if err != nil {
			return s.reject(conn, "login failed: warehouse database unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err = db.PingContext(ctx)
		cancel()
		if err != nil {
			return s.reject(conn, "login failed: warehouse database unavailable")
		}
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
		response := s.runQuery(catalog, query)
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

func (s *Server) runQuery(catalog, query string) []byte {
	db := s.DB
	if s.DBForDatabase != nil {
		var err error
		db, err = s.DBForDatabase(catalog)
		if err != nil {
			return concat(errorToken(50000, "warehouse database unavailable"), done(2, 0))
		}
	}
	if db == nil {
		return concat(errorToken(50000, "SQL backend is unavailable"), done(2, 0))
	}
	query = strings.TrimSpace(query)
	if len(query) > 16*1024 || !safeStatement(query, s.AllowWrites) {
		return concat(errorToken(50000, "statement is outside the local SQL policy"), done(2, 0))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !strings.HasPrefix(strings.ToUpper(query), "SELECT") {
		result, err := db.ExecContext(ctx, query)
		if err != nil {
			return concat(errorToken(50000, "statement failed"), done(2, 0))
		}
		count, _ := result.RowsAffected()
		return done(0x10, uint64(max(count, 0)))
	}
	rows, err := db.QueryContext(ctx, query)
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
	metadata := binary.LittleEndian.AppendUint16([]byte{0x81}, uint16(len(cols)))
	valuesByRow := make([][]any, 0, 16)
	total := len(metadata)
	rowCount := 0
	types := make([]any, len(cols))
	wideInt := make([]bool, len(cols))
	nullable := make([]bool, len(cols))
	for rows.Next() {
		if rowCount >= 1000 {
			return concat(errorToken(50000, "query result exceeds 1000 rows"), done(2, 0))
		}
		values := make([]any, len(cols))
		dest := make([]any, len(cols))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return concat(errorToken(50000, "query result could not be read"), done(2, 0))
		}
		for i, value := range values {
			if value == nil {
				nullable[i] = true
				continue
			}
			if types[i] == nil {
				types[i] = value
			} else if !compatibleSQLValues(types[i], value) {
				return concat(errorToken(50000, "query returned mixed column types"), done(2, 0))
			}
			if iv, ok := value.(int64); ok && (iv < math.MinInt32 || iv > math.MaxInt32) {
				wideInt[i] = true
			}
		}
		for _, value := range values {
			total += estimatedValueBytes(value)
		}
		if total > 4*1024*1024 {
			return concat(errorToken(50000, "query result exceeds 4 MiB"), done(2, 0))
		}
		valuesByRow = append(valuesByRow, values)
		rowCount++
	}
	if err := rows.Err(); err != nil {
		return concat(errorToken(50000, "query result failed"), done(2, 0))
	}
	for i, name := range cols {
		label := str2ucs2(name)
		if len(label) > 256 {
			return concat(errorToken(50000, "column name is too long"), done(2, 0))
		}
		metadata = binary.LittleEndian.AppendUint32(metadata, 0) // UserType
		flags := uint16(0)
		if nullable[i] || types[i] == nil {
			flags = 1
		}
		metadata = binary.LittleEndian.AppendUint16(metadata, flags)
		switch types[i].(type) {
		case int64:
			if wideInt[i] {
				metadata = append(metadata, 0x26, 8)
			} else {
				metadata = append(metadata, 0x26, 4)
			}
		case float64:
			metadata = append(metadata, 0x6d, 8) // FLTN
		case nil:
			metadata = append(metadata, 0x26, 4) // nullable INT
		case bool:
			metadata = append(metadata, 0x68, 1) // nullable BITN
		case []byte:
			metadata = append(metadata, 0xa5)
			metadata = binary.LittleEndian.AppendUint16(metadata, 8000)
		case string:
			metadata = append(metadata, 0xe7)
			metadata = binary.LittleEndian.AppendUint16(metadata, 8000)
			metadata = append(metadata, defaultCollation...)
		case time.Time:
			metadata = append(metadata, 0xe7)
			metadata = binary.LittleEndian.AppendUint16(metadata, 8000)
			metadata = append(metadata, defaultCollation...)
		default:
			return concat(errorToken(50000, "unsupported literal type"), done(2, 0))
		}
		metadata = append(metadata, byte(len(label)/2))
		metadata = append(metadata, label...)
	}
	out := append([]byte(nil), metadata...)
	for _, values := range valuesByRow {
		row := []byte{0xd1}
		for i, value := range values {
			encoded, err := encodeValue(value, types[i], wideInt[i])
			if err != nil {
				return concat(errorToken(50000, "unsupported or oversized SQL value"), done(2, 0))
			}
			row = append(row, encoded...)
		}
		out = append(out, row...)
	}
	return concat(out, done(0x10, uint64(rowCount)))
}

func estimatedValueBytes(value any) int {
	switch v := value.(type) {
	case []byte:
		return len(v)*2 + 2
	case string:
		return len(v)*2 + 2
	case time.Time:
		return len(str2ucs2(v.Format(time.RFC3339Nano))) + 2
	default:
		return 16
	}
}

func compatibleSQLValues(a, b any) bool {
	switch a.(type) {
	case int64:
		_, ok := b.(int64)
		return ok
	case float64:
		_, ok := b.(float64)
		return ok
	case bool:
		_, ok := b.(bool)
		return ok
	case []byte:
		_, ok := b.([]byte)
		return ok
	case string, time.Time:
		_, b1 := b.([]byte)
		_, b2 := b.(string)
		_, b3 := b.(time.Time)
		return b1 || b2 || b3
	default:
		return false
	}
}

func encodeValue(value, typ any, wideInt bool) ([]byte, error) {
	if value == nil {
		if typ == nil {
			return []byte{0}, nil
		}
		switch typ.(type) {
		case int64, float64, bool:
			return []byte{0}, nil
		default:
			return []byte{0xff, 0xff}, nil
		}
	}
	switch v := value.(type) {
	case int64:
		if _, ok := typ.(int64); !ok {
			return nil, fmt.Errorf("type changed")
		}
		if !wideInt {
			b := []byte{4}
			return binary.LittleEndian.AppendUint32(b, uint32(v)), nil
		}
		b := []byte{8}
		return binary.LittleEndian.AppendUint64(b, uint64(v)), nil
	case float64:
		if _, ok := typ.(float64); !ok {
			return nil, fmt.Errorf("type changed")
		}
		return binary.LittleEndian.AppendUint64([]byte{8}, math.Float64bits(v)), nil
	case bool:
		if _, ok := typ.(bool); !ok {
			return nil, fmt.Errorf("type changed")
		}
		if v {
			return []byte{1, 1}, nil
		}
		return []byte{1, 0}, nil
	case []byte:
		if len(v) > 8000 {
			return nil, fmt.Errorf("too long")
		}
		return append(binary.LittleEndian.AppendUint16(nil, uint16(len(v))), v...), nil
	case string:
		enc := str2ucs2(v)
		if len(enc) > 8000 {
			return nil, fmt.Errorf("too long")
		}
		return append(binary.LittleEndian.AppendUint16(nil, uint16(len(enc))), enc...), nil
	case time.Time:
		enc := str2ucs2(v.Format(time.RFC3339Nano))
		if len(enc) > 8000 {
			return nil, fmt.Errorf("too long")
		}
		return append(binary.LittleEndian.AppendUint16(nil, uint16(len(enc))), enc...), nil
	default:
		return nil, fmt.Errorf("unsupported type")
	}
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
