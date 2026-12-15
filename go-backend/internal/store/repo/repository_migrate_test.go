package repo

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	gsqlite "github.com/glebarez/sqlite"
	"go-backend/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPrepareSQLiteLegacyColumnsAddsNodeMetadataColumns(t *testing.T) {
	db, err := gorm.Open(gsqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
	})

	if err := db.Exec(`
		CREATE TABLE node (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name VARCHAR(100) NOT NULL,
			secret VARCHAR(100) NOT NULL,
			server_ip VARCHAR(100) NOT NULL,
			port TEXT NOT NULL,
			interface_name VARCHAR(200),
			version VARCHAR(100),
			http INTEGER NOT NULL DEFAULT 0,
			tls INTEGER NOT NULL DEFAULT 0,
			socks INTEGER NOT NULL DEFAULT 0,
			created_time INTEGER NOT NULL,
			updated_time INTEGER,
			status INTEGER NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create legacy node table: %v", err)
	}

	if err := prepareSQLiteLegacyColumns(db); err != nil {
		t.Fatalf("prepareSQLiteLegacyColumns: %v", err)
	}

	m := db.Migrator()
	for _, field := range []string{"Remark", "ExpiryTime", "RenewalCycle", "NftError", "ForwardMode"} {
		if !m.HasColumn(&model.Node{}, field) {
			t.Fatalf("expected node.%s column to exist", field)
		}
	}
}

func TestOpenBackfillsSQLiteLegacyForwardColumns(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-forward.db")
	db, err := gorm.Open(gsqlite.Open(dbPath), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}

	if err := db.Exec(`
		CREATE TABLE forward (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			user_name VARCHAR(100) NOT NULL,
			name VARCHAR(100) NOT NULL,
			tunnel_id INTEGER NOT NULL,
			remote_addr TEXT NOT NULL,
			strategy VARCHAR(100) NOT NULL DEFAULT 'fifo',
			in_flow INTEGER NOT NULL DEFAULT 0,
			out_flow INTEGER NOT NULL DEFAULT 0,
			created_time INTEGER NOT NULL,
			updated_time INTEGER NOT NULL,
			status INTEGER NOT NULL,
			inx INTEGER NOT NULL DEFAULT 0,
			speed_id INTEGER
		)
	`).Error; err != nil {
		t.Fatalf("create legacy forward table: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO forward(id, user_id, user_name, name, tunnel_id, remote_addr, strategy, in_flow, out_flow, created_time, updated_time, status, inx, speed_id)
		VALUES(1, 2, 'legacy-user', 'legacy-forward', 3, '127.0.0.1:9000', 'fifo', 0, 0, 1, 1, 1, 0, NULL)
	`).Error; err != nil {
		t.Fatalf("insert legacy forward: %v", err)
	}
	if sqlDB, _ := db.DB(); sqlDB != nil {
		_ = sqlDB.Close()
	}

	r, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open migrated sqlite: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	m := r.DB().Migrator()
	for _, field := range []string{"MaxConn", "IPMaxConn", "IPSpeedID", "ProxyProtocol", "PauseReason", "PausePending", "ResumePending"} {
		if !m.HasColumn(&model.Forward{}, field) {
			t.Fatalf("expected forward.%s column to exist", field)
		}
	}

	var maxConn, ipMaxConn, proxyProtocol, pausePending, resumePending int
	var ipSpeedID sql.NullInt64
	if err := r.DB().Raw(`SELECT max_conn, ip_max_conn, ip_speed_id, proxy_protocol, pause_pending, resume_pending FROM forward WHERE id = 1`).Row().Scan(&maxConn, &ipMaxConn, &ipSpeedID, &proxyProtocol, &pausePending, &resumePending); err != nil {
		t.Fatalf("query forward defaults: %v", err)
	}
	if maxConn != 0 || ipMaxConn != 0 || ipSpeedID.Valid || proxyProtocol != 0 || pausePending != 0 || resumePending != 0 {
		t.Fatalf("expected default forward columns 0/0/NULL/0/0/0, got max_conn=%d ip_max_conn=%d ip_speed_id=%+v proxy_protocol=%d pause_pending=%d resume_pending=%d", maxConn, ipMaxConn, ipSpeedID, proxyProtocol, pausePending, resumePending)
	}
}

func TestMigrateSchemaClearsSpeedLimitTunnelBinding(t *testing.T) {
	db, err := gorm.Open(gsqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
	})

	if err := db.Exec(`CREATE TABLE schema_version (version INTEGER NOT NULL DEFAULT 0)`).Error; err != nil {
		t.Fatalf("create schema_version: %v", err)
	}
	if err := db.Exec(`INSERT INTO schema_version(version) VALUES(?)`, 3).Error; err != nil {
		t.Fatalf("seed schema_version: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE speed_limit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name VARCHAR(100) NOT NULL,
			speed INTEGER NOT NULL,
			tunnel_id INTEGER,
			tunnel_name VARCHAR(100),
			created_time INTEGER NOT NULL,
			updated_time INTEGER,
			status INTEGER NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create speed_limit: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO speed_limit(name, speed, tunnel_id, tunnel_name, created_time, updated_time, status)
		VALUES(?, ?, ?, ?, ?, ?, ?)
	`, "legacy-speed-limit", 100, 101, "legacy-tunnel", 1, 1, 1).Error; err != nil {
		t.Fatalf("seed speed_limit: %v", err)
	}

	if err := migrateSchema(db); err != nil {
		t.Fatalf("migrateSchema: %v", err)
	}

	var tunnelID sql.NullInt64
	var tunnelName sql.NullString
	if err := db.Raw(`SELECT tunnel_id, tunnel_name FROM speed_limit WHERE name = ?`, "legacy-speed-limit").Row().Scan(&tunnelID, &tunnelName); err != nil {
		t.Fatalf("query speed_limit: %v", err)
	}
	if tunnelID.Valid {
		t.Fatalf("expected tunnel_id cleared to NULL, got %d", tunnelID.Int64)
	}
	if tunnelName.Valid {
		t.Fatalf("expected tunnel_name cleared to NULL, got %q", tunnelName.String)
	}

	var schemaVersion int
	if err := db.Raw(`SELECT version FROM schema_version LIMIT 1`).Row().Scan(&schemaVersion); err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if schemaVersion != currentSchemaVersion {
		t.Fatalf("expected schema version %d, got %d", currentSchemaVersion, schemaVersion)
	}
}

func TestOpenCreatesOnlyCoreSQLiteTables(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "core-tables.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	var tables []string
	if err := r.DB().Raw(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name ASC`).Scan(&tables).Error; err != nil {
		t.Fatalf("list sqlite tables: %v", err)
	}

	want := []string{
		"chain_tunnel",
		"counter_epoch",
		"counter_stream",
		"forward",
		"forward_port",
		"nft_counter_state",
		"node",
		"node_kernel",
		"node_uninstall",
		"pending_forward_cleanup",
		"schema_version",
		"speed_limit",
		"statistics_flow",
		"traffic_cursor",
		"tunnel",
		"user",
		"user_tunnel",
		"vite_config",
	}
	if !slices.Equal(tables, want) {
		t.Fatalf("tables = %v, want %v", tables, want)
	}
}

// A panel whose node table predates nft_error (every column but that one)
// must be able to add a server after upgrading.
func TestOpenAddsMissingNodeColumnsSoNodesCanBeCreated(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	r, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := r.DB().Exec("ALTER TABLE node DROP COLUMN nft_error").Error; err != nil {
		t.Fatalf("drop column: %v", err)
	}
	_ = r.Close()

	r, err = Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer r.Close()
	if !r.DB().Migrator().HasColumn(&model.Node{}, "nft_error") {
		t.Fatal("node.nft_error was not added back")
	}
	if err := r.CreateNode("n1", "secret", "203.0.113.1", "203.0.113.1", nil, "1000-2000", nil, nil, nil, nil, nil,
		0, 0, 0, 1, 0, "[::]", "[::]", 0, 0, nil, nil, nil, nil, "agent"); err != nil {
		t.Fatalf("create node: %v", err)
	}
}

func TestGetUsedPortsOnNodeAsMapIncludesForwardAndChainPorts(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "used-ports.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	if err := r.DB().Exec(`INSERT INTO forward_port(forward_id, node_id, port) VALUES(1, 9, 44322)`).Error; err != nil {
		t.Fatalf("seed forward_port: %v", err)
	}
	if err := r.DB().Exec(`INSERT INTO chain_tunnel(tunnel_id, chain_type, node_id, port, protocol, strategy) VALUES(1, '2', 9, 44323, 'tls', 'round')`).Error; err != nil {
		t.Fatalf("seed chain_tunnel: %v", err)
	}

	used, err := r.GetUsedPortsOnNodeAsMap(9)
	if err != nil {
		t.Fatalf("GetUsedPortsOnNodeAsMap: %v", err)
	}
	for _, p := range []int{44322, 44323} {
		if !used[p] {
			t.Fatalf("expected port %d to be marked used, map=%v", p, used)
		}
	}
}
