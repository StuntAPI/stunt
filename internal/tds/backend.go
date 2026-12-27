package tds

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"sync"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	_ "modernc.org/sqlite"
)

// WarehouseBackend owns one independent database per live Fabric warehouse.
// The default is disposable in-memory SQLite. A configured sidecar DSN is
// accepted only with an explicit disposable assertion and loopback TCP host.
type WarehouseBackend struct {
	mu        sync.Mutex
	local     map[string]*sql.DB
	base      *msdsn.Config
	sidecarID string
	closed    bool
}

var warehouseDatabaseName = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const maxWarehouseDatabases = 128

// IsWarehouseDatabaseName reports whether a database name is a GUID-shaped
// Fabric warehouse ID suitable for the single-database sidecar configuration.
func IsWarehouseDatabaseName(s string) bool { return warehouseDatabaseName.MatchString(s) }

// NewWarehouseBackend builds either the isolated in-process backend or an
// explicitly enabled SQL Server sidecar backend. dsn must come from the
// caller's environment; errors from parsing are deliberately sanitized.
func NewWarehouseBackend(dsn string, disposable bool, sidecarID string) (*WarehouseBackend, error) {
	if strings.TrimSpace(dsn) == "" {
		if disposable || sidecarID != "" {
			return nil, fmt.Errorf("sidecar settings require a SQL Server DSN")
		}
		return &WarehouseBackend{local: make(map[string]*sql.DB)}, nil
	}
	if !disposable {
		return nil, fmt.Errorf("SQL Server sidecar requires tds_backend_disposable: true")
	}
	if !warehouseDatabaseName.MatchString(sidecarID) {
		return nil, fmt.Errorf("SQL Server sidecar requires a configured warehouse GUID")
	}
	cfg, err := msdsn.Parse(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid local SQL Server sidecar DSN")
	}
	if (len(cfg.Protocols) > 1 || len(cfg.Protocols) == 1 && cfg.Protocols[0] != "tcp") || cfg.Instance != "" || cfg.FailOverPartner != "" || !(cfg.Host == "localhost" || cfg.Host == "127.0.0.1" || cfg.Host == "::1") {
		return nil, fmt.Errorf("SQL Server sidecar must use loopback TCP")
	}
	if cfg.Database != sidecarID {
		return nil, fmt.Errorf("sidecar DSN database must match configured warehouse GUID")
	}
	cfg.LogFlags = 0
	if strings.TrimSpace(cfg.User) == "" || strings.TrimSpace(cfg.Password) == "" || strings.EqualFold(strings.TrimSpace(cfg.User), "sa") {
		return nil, fmt.Errorf("sidecar DSN requires a non-sa SQL login")
	}
	for key := range cfg.Parameters {
		key = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, " ", ""), "_", ""))
		if strings.Contains(key, "auth") || strings.Contains(key, "trustedconnection") || strings.Contains(key, "integratedsecurity") || strings.Contains(key, "accesstoken") {
			return nil, fmt.Errorf("sidecar DSN must use SQL login authentication")
		}
	}
	return &WarehouseBackend{base: &cfg, sidecarID: sidecarID, local: make(map[string]*sql.DB)}, nil
}

// DB returns the isolated database associated with a live warehouse ID.
func (b *WarehouseBackend) DB(id string) (*sql.DB, error) {
	if id == "" {
		return nil, fmt.Errorf("empty warehouse ID")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, fmt.Errorf("backend is closed")
	}
	if db := b.local[id]; db != nil {
		return db, nil
	}
	if b.base == nil {
		if len(b.local) >= maxWarehouseDatabases {
			return nil, fmt.Errorf("local warehouse database limit reached")
		}
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		b.local[id] = db
		return db, nil
	}
	if id != b.sidecarID {
		return nil, fmt.Errorf("sidecar is scoped to one configured warehouse")
	}
	db := sql.OpenDB(mssql.NewConnectorConfig(*b.base))
	b.local[id] = db
	return db, nil
}

// Prune closes local pools for IDs that are no longer live. SQL Server
// sidecar databases themselves remain operator-managed, but their pool closes.
func (b *WarehouseBackend) Prune(live map[string]struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, db := range b.local {
		if _, ok := live[id]; ok {
			continue
		}
		_ = db.Close()
		delete(b.local, id)
	}
}

// Close releases all local pools. SQL Server databases are retained on the
// explicitly disposable sidecar so users can inspect fixture state.
func (b *WarehouseBackend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	var first error
	for _, db := range b.local {
		if err := db.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
