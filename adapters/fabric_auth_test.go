package adapters_test

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"encoding/json"
	mssql "github.com/microsoft/go-mssqldb"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"stuntapi.com/stunt/internal/engine"
	"stuntapi.com/stunt/internal/manifest"
)

func TestFabricEntraBinding(t *testing.T) {
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	fabric := filepath.Join(dir, "microsoft-fabric-style")
	services := map[string]manifest.Service{
		"entra":  {Adapter: filepath.Join(dir, "entra-id-style")},
		"fabric": {Adapter: fabric, Config: map[string]any{"entra_tenant_id": "local-directory", "entra_client_id": "reports", "tds_plaintext": true}},
	}
	root := t.TempDir()
	e, err := engine.New(&manifest.Manifest{Path: filepath.Join(root, "stunt.yaml"), Version: 1, Network: manifest.Network{Mode: "port"}, Services: services})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	addresses, cancel, err := e.ServeForTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	issue := func(tenant, client, resource string) string {
		t.Helper()
		form := url.Values{"client_id": {client}, "client_secret": {"synthetic"}, "grant_type": {"client_credentials"}, "scope": {resource + "/.default"}}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, addresses["entra"]+"/"+tenant+"/oauth2/v2.0/token", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct {
			Token string `json:"access_token"`
		}
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&body) != nil || body.Token == "" {
			t.Fatalf("local token issuance failed (HTTP %d)", resp.StatusCode)
		}
		return "Bearer " + body.Token
	}
	const api = "https://api.fabric.microsoft.com"
	valid := issue("local-directory", "reports", api)
	for _, test := range []struct {
		name    string
		headers []string
		want    int
	}{
		{"matching", []string{valid}, 200},
		{"absent", nil, 401},
		{"placeholder", []string{"Bearer local"}, 401},
		{"duplicate", []string{valid, valid}, 401},
		{"changed signature", []string{valid + "x"}, 401},
		{"other tenant", []string{issue("other", "reports", api)}, 401},
		{"other client", []string{issue("local-directory", "other", api)}, 401},
		{"SQL audience", []string{issue("local-directory", "reports", "https://database.windows.net")}, 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, addresses["fabric"]+"/v1/workspaces", nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, header := range test.headers {
				req.Header.Add("Authorization", header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != test.want {
				t.Fatalf("got %d, want %d", resp.StatusCode, test.want)
			}
		})
	}
	sqlToken := issue("local-directory", "reports", "https://database.windows.net")
	testWarehouseDriver(t, addresses["fabric"]+fabricWarehouses, root, valid, sqlToken)
}

func testWarehouseDriver(t *testing.T, warehouses, root, restToken, sqlToken string) {
	t.Helper()
	request := func(method, path, body string, want int) fabricResponse {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, warehouses+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", restToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, resp.StatusCode, want)
		}
		var result fabricResponse
		if method != "DELETE" {
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	warehouse := request("POST", "", `{"displayName":"Sales"}`, 201)
	path := "/" + warehouse.ID
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	connect := func(dsn, auth string) (*sql.Conn, error) {
		connector, err := mssql.NewAccessTokenConnector(dsn, func() (string, error) { return strings.TrimPrefix(auth, "Bearer "), nil })
		if err != nil {
			return nil, err
		}
		db := sql.OpenDB(connector)
		t.Cleanup(func() { db.Close() })
		conn, err := db.Conn(ctx)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { conn.Close() })
		return conn, nil
	}
	read := func(db *sql.Conn) error {
		var number, large, fraction, missing any
		var label string
		if err := db.QueryRowContext(ctx, "SELECT 73 AS value, 'fixture' AS label, 4294967296 AS large_value, 2.5 AS fraction, NULL AS missing").Scan(&number, &label, &large, &fraction, &missing); err != nil {
			return err
		}
		if number != int64(73) || label != "fixture" || large != int64(4294967296) || fraction != 2.5 || missing != nil {
			return errors.New("incorrect SQL row")
		}
		return nil
	}
	var listeners []string
	var held []*sql.Conn
	for _, suffix := range []string{"", "?transport=plaintext"} {
		dsn := request("GET", path+"/connectionString"+suffix, "", 200).ConnectionString
		if suffix == "" {
			dsn += "certificate=" + filepath.Join(root, ".stunt", "ca", "ca.pem") + ";"
		}
		conn, err := connect(dsn, sqlToken)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
		if err := read(conn); err != nil {
			t.Fatalf("advertised listener failed: %v", err)
		}
		var refused mssql.Error
		if _, err := connect(dsn, restToken); !errors.As(err, &refused) || refused.Number != 18456 {
			t.Fatal("expected SQL login refusal for REST token")
		}
		listeners = append(listeners, dsn)
	}
	request("DELETE", path, "", 200)
	for i, dsn := range listeners {
		var refused mssql.Error
		if err := read(held[i]); !errors.As(err, &refused) || refused.Number != 18456 {
			t.Fatal("deleted catalog still readable on original connection")
		}
		if _, err := connect(dsn, sqlToken); !errors.As(err, &refused) || refused.Number != 18456 {
			t.Fatal("expected denial for deleted warehouse")
		}
	}

}

func TestFabricInvalidBinding(t *testing.T) {
	dir, err := filepath.Abs("microsoft-fabric-style")
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reservation.Addr().(*net.TCPAddr)
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	// The engine starts services in sorted order. A late configuration
	// error must release the HTTP port already opened for the first service.
	e, err := engine.New(&manifest.Manifest{
		Path:    filepath.Join(t.TempDir(), "stunt.yaml"),
		Version: 1,
		Network: manifest.Network{Mode: "port", BasePort: addr.Port},
		Services: map[string]manifest.Service{
			"earlier": {},
			"fabric":  {Adapter: dir, Config: map[string]any{"entra_client_id": ""}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	_, cancel, err := e.ServeAtBasePorts(t.Context())
	if err == nil {
		cancel()
		t.Fatal("empty client binding must fail startup")
	}
	if !strings.Contains(err.Error(), "entra_client_id") {
		t.Fatal("expected a client configuration error")
	}
	rebound, err := net.Listen("tcp4", addr.String())
	if err != nil {
		t.Fatalf("startup leaked earlier listener: %v", err)
	}
	if err := rebound.Close(); err != nil {
		t.Fatal(err)
	}
}
