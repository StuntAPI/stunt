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
	_ "modernc.org/sqlite"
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
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	server := &Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		Authenticate: func(token string) error {
			if token != "local-test-token" {
				return fmt.Errorf("rejected")
			}
			return nil
		},
		ResolveDatabase: func(database string) (string, error) {
			if database != "sales-id" {
				return "", fmt.Errorf("unknown warehouse")
			}
			return database, nil
		},
		DB: db,
	}
	plainServer := &Server{Plaintext: true, Authenticate: server.Authenticate, ResolveDatabase: server.ResolveDatabase, DB: db}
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
	defer func() { _ = ln.Close(); _ = plainLn.Close(); server.Close(); plainServer.Close(); _ = db.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port
	plainPort := plainLn.Addr().(*net.TCPAddr).Port
	query := func(port int, encryption, token string, sqlText string, want int64) error {
		dsn := fmt.Sprintf("server=localhost;port=%d;database=sales-id;encrypt=%s;trustservercertificate=false;certificate=%s;dial timeout=5", port, encryption, ca.CertPath)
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
			if err := query(mode.port, mode.encrypt, "local-test-token", "SELECT 42 AS value", 42); err != nil {
				t.Fatal(err)
			}
			if err := query(mode.port, mode.encrypt, "local-test-token", "SELECT 73 AS value", 73); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := query(port, "mandatory", "wrong-token", "SELECT 1", 1); err == nil || strings.Contains(err.Error(), "wrong-token") {
		t.Fatalf("invalid token result = %v", err)
	}
	if err := query(port, "disable", "local-test-token", "SELECT 1", 1); err == nil {
		t.Fatal("secure listener accepted explicit plaintext")
	}
	if err := query(plainPort, "mandatory", "local-test-token", "SELECT 1", 1); err == nil {
		t.Fatal("plaintext listener accepted mandatory TLS")
	}
	if err := query(port, "mandatory", "local-test-token", "DELETE FROM sqlite_master", 0); err == nil {
		t.Fatal("mutation was accepted")
	}
}
