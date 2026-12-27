package tds

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"stuntapi.com/stunt/internal/netutil"
)

func TestServerWithRealMSSQLDriver(t *testing.T) {
	ca, err := netutil.EnsureCA(filepath.Join(t.TempDir(), "ca"))
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, err := ca.Leaf("localhost")
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := NewWarehouseBackend("", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if response := (&Server{DBForDatabase: backend.DB}).runQuery("sales-id", "CREATE TABLE denied (id INTEGER)"); len(response) == 0 || response[0] != 0xaa {
		t.Fatal("default backend accepted table creation")
	}
	server := &Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		Authenticate: func(token string) error {
			if token != "local-test-token" {
				return fmt.Errorf("rejected")
			}
			return nil
		},
		ResolveDatabase: func(database string) (string, error) {
			if database != "sales-id" && database != "other-id" {
				return "", fmt.Errorf("unknown warehouse")
			}
			return database, nil
		},
		DBForDatabase: backend.DB,
		AllowWrites:   true,
	}
	plainServer := &Server{Plaintext: true, Authenticate: server.Authenticate, ResolveDatabase: server.ResolveDatabase, DBForDatabase: backend.DB, AllowWrites: true}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(ln) }()
	plainLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = plainServer.Serve(plainLn) }()
	defer func() { _ = ln.Close(); _ = plainLn.Close(); server.Close(); plainServer.Close(); _ = backend.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	plainPort := plainLn.Addr().(*net.TCPAddr).Port
	query := func(port int, encryption, token, catalog, sqlText string, want int64) error {
		dsn := fmt.Sprintf("server=localhost;port=%d;database=%s;encrypt=%s;trustservercertificate=false;certificate=%s;dial timeout=5", port, catalog, encryption, ca.CertPath)
		connector, err := mssql.NewAccessTokenConnector(dsn, func() (string, error) { return token, nil })
		if err != nil {
			return err
		}
		client := sql.OpenDB(connector)
		defer client.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var got int64
		if err := client.QueryRowContext(ctx, sqlText).Scan(&got); err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("query returned %d, want %d", got, want)
		}
		return nil
	}
	for _, mode := range []struct {
		name, encrypt string
		port          int
	}{{"verified TLS", "mandatory", port}, {"explicit loopback plaintext", "disable", plainPort}} {
		t.Run(mode.name, func(t *testing.T) {
			if err := query(mode.port, mode.encrypt, "local-test-token", "sales-id", "SELECT 42 AS value", 42); err != nil {
				t.Fatal(err)
			}
			if err := query(mode.port, mode.encrypt, "local-test-token", "sales-id", "SELECT 73 AS value", 73); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := query(port, "mandatory", "wrong-token", "sales-id", "SELECT 1", 1); err == nil || strings.Contains(err.Error(), "wrong-token") {
		t.Fatalf("invalid token result = %v", err)
	}
	if err := query(port, "disable", "local-test-token", "sales-id", "SELECT 1", 1); err == nil {
		t.Fatal("secure listener accepted explicit plaintext")
	}
	if err := query(plainPort, "mandatory", "local-test-token", "sales-id", "SELECT 1", 1); err == nil {
		t.Fatal("plaintext listener accepted mandatory TLS")
	}
	if err := query(port, "mandatory", "local-test-token", "sales-id", "DELETE FROM sqlite_master", 0); err == nil {
		t.Fatal("mutation was accepted")
	}
	clientFor := func(catalog string) (*sql.DB, error) {
		dsn := fmt.Sprintf("server=localhost;port=%d;database=%s;encrypt=mandatory;trustservercertificate=false;certificate=%s;dial timeout=5", port, catalog, ca.CertPath)
		connector, err := mssql.NewAccessTokenConnector(dsn, func() (string, error) { return "local-test-token", nil })
		if err != nil {
			return nil, err
		}
		return sql.OpenDB(connector), nil
	}
	client, err := clientFor("sales-id")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Exec("CREATE TABLE readings (id INTEGER PRIMARY KEY, label TEXT, amount REAL)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := client.Exec("INSERT INTO readings (label, amount) VALUES ('north', 12.5), ('south', 7.25)"); err != nil {
		t.Fatalf("insert rows: %v", err)
	}
	rows, err := client.Query("SELECT label, amount FROM readings ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	var amounts []float64
	for rows.Next() {
		var n string
		var a float64
		if err := rows.Scan(&n, &a); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
		amounts = append(amounts, a)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(names) != "[north south]" || fmt.Sprint(amounts) != "[12.5 7.25]" {
		t.Fatalf("rows = %v / %v", names, amounts)
	}
	wideRows, err := client.Query("SELECT 1 AS n UNION ALL SELECT NULL UNION ALL SELECT 4294967297")
	if err != nil {
		t.Fatalf("query mixed-width nullable integer: %v", err)
	}
	var gotInts []int64
	for wideRows.Next() {
		var n sql.NullInt64
		if err := wideRows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n.Valid {
			gotInts = append(gotInts, n.Int64)
		}
	}
	if err := wideRows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = wideRows.Close()
	if fmt.Sprint(gotInts) != "[1 4294967297]" {
		t.Fatalf("wide nullable integers = %v", gotInts)
	}
	mixed, err := client.Query("SELECT 1 AS value UNION ALL SELECT 'text' AS value")
	if err == nil {
		if mixed != nil {
			_ = mixed.Close()
		}
		t.Fatal("mixed-type column was not rejected")
	}
	other, err := clientFor("other-id")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Query("SELECT * FROM readings"); err == nil {
		t.Fatal("warehouse table leaked into another catalog")
	}
}

func TestWarehouseBackendSidecarRequiresDisposableLoopback(t *testing.T) {
	const warehouseID = "00000000-0000-4000-8000-000000000001"
	if _, err := NewWarehouseBackend("sqlserver://user:secret@localhost:1433?database="+warehouseID, false, warehouseID); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unenabled sidecar result = %v", err)
	}
	for _, dsn := range []string{"sqlserver://user:secret@example.com:1433?database=" + warehouseID, "sqlserver://user:secret@127.0.0.1:1433?database=" + warehouseID} {
		b, err := NewWarehouseBackend(dsn, true, warehouseID)
		if strings.Contains(fmt.Sprint(err), "secret") {
			t.Fatalf("credential leaked in error: %v", err)
		}
		if strings.Contains(dsn, "example.com") {
			if err == nil {
				t.Fatal("remote sidecar accepted")
			}
			continue
		}
		if err != nil {
			t.Fatalf("loopback sidecar rejected: %v", err)
		}
		_ = b.Close()
	}
	for _, dsn := range []string{
		"sqlserver://sa:secret@127.0.0.1:1433?database=" + warehouseID,
		"sqlserver://user:secret@localhost:1433?database=other",
		"sqlserver://user:secret@localhost\\instance?database=" + warehouseID,
	} {
		if b, err := NewWarehouseBackend(dsn, true, warehouseID); err == nil {
			_ = b.Close()
			t.Errorf("unsafe sidecar DSN accepted")
		}
	}
}

func TestStatementPolicyDefaultsToReadOnlyAndRejectsEscapeRoutes(t *testing.T) {
	for _, query := range []string{
		"CREATE TABLE sample (id INTEGER)",
		"INSERT INTO sample VALUES (1)",
		"ATTACH DATABASE '/tmp/other.db' AS other",
		"PRAGMA database_list",
		"SELECT load_extension('x')",
		"SELECT * INTO copied FROM sample",
		"SELECT 1; SELECT 2",
		"SELECT * FROM other.dbo.secret",
	} {
		if safeStatement(query, false) {
			t.Errorf("read-only policy accepted %q", query)
		}
	}
	for _, query := range []string{"CREATE TABLE sample (id INTEGER)", "INSERT INTO sample VALUES (1)", "UPDATE sample SET id=2", "DELETE FROM sample"} {
		if !safeStatement(query, true) {
			t.Errorf("write policy rejected %q", query)
		}
	}
	if !safeStatement("SELECT id FROM dbo.sample WHERE id = 1", false) {
		t.Fatal("ordinary schema-qualified read was rejected")
	}
	if safeStatement("CREATE VIEW v AS SELECT 1", true) || safeStatement("BEGIN", true) || safeStatement("SELECT 1; SELECT 2", true) {
		t.Fatal("unsupported DDL, transaction or batch was accepted")
	}
}

func TestSQLResultLimitsAreEnforced(t *testing.T) {
	backend, err := NewWarehouseBackend("", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	db, err := backend.DB("warehouse-id")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE sample (id INTEGER, payload TEXT)"); err != nil {
		t.Fatal(err)
	}
	insert, err := db.Prepare("INSERT INTO sample (id, payload) VALUES (?, ?)")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1001; i++ {
		if _, err := insert.Exec(i, "small"); err != nil {
			t.Fatal(err)
		}
	}
	_ = insert.Close()
	server := &Server{DBForDatabase: backend.DB, AllowWrites: true}
	if response := server.runQuery("warehouse-id", "SELECT id FROM sample"); len(response) == 0 || response[0] != 0xaa {
		t.Fatal("1001-row result exceeded the configured result limit")
	}
	if _, err := db.Exec("DELETE FROM sample"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO sample (id, payload) VALUES (1, ?)", strings.Repeat("x", 3*1024*1024)); err != nil {
		t.Fatal(err)
	}
	if response := server.runQuery("warehouse-id", "SELECT payload FROM sample"); len(response) == 0 || response[0] != 0xaa {
		t.Fatal("oversized text result exceeded the configured byte limit")
	}
}

func TestWarehouseBackendPrunesDeletedCatalogData(t *testing.T) {
	backend, err := NewWarehouseBackend("", false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	db, err := backend.DB("deleted-warehouse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE private_data (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	backend.Prune(map[string]struct{}{})
	reopened, err := backend.DB("deleted-warehouse")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Query("SELECT * FROM private_data"); err == nil {
		t.Fatal("deleted warehouse data survived backend pruning")
	}
}

func TestStatementBoundaries(t *testing.T) {
	for _, query := range []string{
		"SELECT 1 SELECT 2", "SELECT 1 DELETE FROM ledger", "SELECT 1 UPDATE ledger SET amount=0",
		"SELECT 1 DROP TABLE ledger", "SELECT * FROM other..ledger", "SELECT 1 BEGIN TRANSACTION",
		"SELECT 1 GRANT SELECT ON ledger TO reader", "INSERT INTO ledger VALUES (1) DELETE FROM ledger",
	} {
		if safeStatement(query, true) || safeStatement(query, false) {
			t.Errorf("accepted %q", query)
		}
	}
	for _, query := range []string{
		"SELECT 1 UNION ALL SELECT NULL UNION ALL SELECT 4294967297",
		"SELECT 'DELETE; DROP TABLE' AS label", "SELECT a.id, b.id FROM dbo.a a JOIN dbo.b b ON a.id=b.id",
		"SELECT * FROM (SELECT 1 AS n) AS nested", "SELECT 1.5, 2.5", "UPDATE ledger SET amount=0",
	} {
		if !safeStatement(query, true) {
			t.Errorf("refused %q", query)
		}
	}
}
