package engine

import (
	"crypto/tls"
	"database/sql"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	sk "go.starlark.net/starlark"
	"stuntapi.com/stunt/internal/manifest"
	"stuntapi.com/stunt/internal/netutil"
	"stuntapi.com/stunt/internal/tds"
)

func startFabricTDS(name string, st *serviceState, svc manifest.Service, manifestPath string) (func(), error) {
	if st == nil || st.adapter == nil || st.adapter.ID != "microsoft-fabric-style" {
		return func() {}, nil
	}
	tenant, client := "mock-tenant", ""
	if _, ok := svc.Config["entra_tenant_id"]; ok {
		tenant, _ = svc.Config["entra_tenant_id"].(string)
		if strings.TrimSpace(tenant) == "" {
			return nil, fmt.Errorf("service %s: entra_tenant_id must be nonempty", name)
		}
	}
	if _, ok := svc.Config["entra_client_id"]; ok {
		client, _ = svc.Config["entra_client_id"].(string)
		if strings.TrimSpace(client) == "" {
			return nil, fmt.Errorf("service %s: entra_client_id must be nonempty", name)
		}
	}
	plain, ok := svc.Config["tds_plaintext"].(bool)
	if _, exists := svc.Config["tds_plaintext"]; exists && !ok {
		return nil, fmt.Errorf("service %s: tds_plaintext must be boolean", name)
	}
	caDir := filepath.Join(filepath.Dir(manifestPath), ".stunt", "ca")
	ca, err := netutil.EnsureCA(caDir)
	if err != nil {
		return nil, fmt.Errorf("service %s: prepare local TDS CA: %w", name, err)
	}
	certPEM, keyPEM, err := ca.Leaf("localhost")
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("open synthetic warehouse: %w", err)
	}
	db.SetMaxOpenConns(1)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("listen for Fabric TDS: %w", err)
	}
	server := &tds.Server{TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}, Authenticate: func(token string) error {
		return tds.VerifyEntra(token, tenant, client, "https://database.windows.net")
	}, DB: db}
	server.ResolveDatabase = func(database string) (string, error) {
		items, err := st.store.Collection("items")
		if err != nil {
			return "", fmt.Errorf("warehouse catalog unavailable: %w", err)
		}
		docs, err := items.List()
		if err != nil {
			return "", fmt.Errorf("warehouse catalog unavailable: %w", err)
		}
		var named string
		for _, item := range docs {
			if item["type"] != "Warehouse" {
				continue
			}
			id, _ := item["id"].(string)
			if id == database {
				return id, nil
			}
			if item["displayName"] == database {
				named = id
			}
		}
		if named != "" {
			return named, nil
		}
		return "", fmt.Errorf("unknown warehouse")
	}
	st.tdsAddr = ln.Addr().String()
	listeners := []net.Listener{ln}
	servers := []*tds.Server{server}
	go func() { _ = server.Serve(ln) }()
	if plain {
		plainLn, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			ln.Close()
			db.Close()
			return nil, fmt.Errorf("listen for local plaintext TDS: %w", err)
		}
		serverPlain := &tds.Server{Plaintext: true, Authenticate: server.Authenticate, ResolveDatabase: server.ResolveDatabase, DB: db}
		st.tdsPlainAddr = plainLn.Addr().String()
		listeners = append(listeners, plainLn)
		servers = append(servers, serverPlain)
		go func() { _ = serverPlain.Serve(plainLn) }()
	}
	st.builtins["fabric_tds_address"] = sk.NewBuiltin("fabric_tds_address", func(_ *sk.Thread, _ *sk.Builtin, args sk.Tuple, _ []sk.Tuple) (sk.Value, error) {
		if len(args) != 0 {
			return nil, fmt.Errorf("fabric_tds_address takes no arguments")
		}
		return sk.String(st.tdsAddr), nil
	})
	st.builtins["fabric_tds_plain_address"] = sk.NewBuiltin("fabric_tds_plain_address", func(_ *sk.Thread, _ *sk.Builtin, args sk.Tuple, _ []sk.Tuple) (sk.Value, error) {
		if len(args) != 0 {
			return nil, fmt.Errorf("fabric_tds_plain_address takes no arguments")
		}
		return sk.String(st.tdsPlainAddr), nil
	})
	return func() {
		for _, l := range listeners {
			_ = l.Close()
		}
		for _, server := range servers {
			server.Close()
		}
		_ = db.Close()
	}, nil
}
