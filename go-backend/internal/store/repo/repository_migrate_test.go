package repo

import (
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
	for _, field := range []string{"Remark", "ExpiryTime", "RenewalCycle", "NftError"} {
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
			strategy VARCHAR(100) NOT NULL DEFAULT 'round',
			in_flow INTEGER NOT NULL DEFAULT 0,
			out_flow INTEGER NOT NULL DEFAULT 0,
			created_time INTEGER NOT NULL,
			updated_time INTEGER NOT NULL,
			status INTEGER NOT NULL,
			inx INTEGER NOT NULL DEFAULT 0
		)
	`).Error; err != nil {
		t.Fatalf("create legacy forward table: %v", err)
	}
	if err := db.Exec(`
		INSERT INTO forward(id, user_id, user_name, name, tunnel_id, remote_addr, strategy, in_flow, out_flow, created_time, updated_time, status, inx)
		VALUES(1, 2, 'legacy-user', 'legacy-forward', 3, '127.0.0.1:9000', 'round', 0, 0, 1, 1, 1, 0)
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
	for _, field := range []string{"ProxyProtocol", "ProxyProtocolReceive", "ProxyProtocolSend", "PauseReason", "PausePending", "ResumePending"} {
		if !m.HasColumn(&model.Forward{}, field) {
			t.Fatalf("expected forward.%s column to exist", field)
		}
	}

	var proxyProtocol, proxyReceive, proxySend, pausePending, resumePending int
	if err := r.DB().Raw(`SELECT proxy_protocol, proxy_protocol_receive, proxy_protocol_send, pause_pending, resume_pending FROM forward WHERE id = 1`).Row().Scan(&proxyProtocol, &proxyReceive, &proxySend, &pausePending, &resumePending); err != nil {
		t.Fatalf("query forward defaults: %v", err)
	}
	if proxyProtocol != 0 || proxyReceive != 0 || proxySend != 0 || pausePending != 0 || resumePending != 0 {
		t.Fatalf("expected default forward columns 0/0/0/0/0, got proxy_protocol=%d receive=%d send=%d pause_pending=%d resume_pending=%d", proxyProtocol, proxyReceive, proxySend, pausePending, resumePending)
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
		"statistics_flow",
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
		0, 1, "[::]", "[::]", 0, nil); err != nil {
		t.Fatalf("create node: %v", err)
	}
}

func TestGetUsedPortsOnNodeAsMapIncludesForwardPorts(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "used-ports.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	if err := r.DB().Exec(`INSERT INTO forward_port(forward_id, node_id, port) VALUES(1, 9, 44322)`).Error; err != nil {
		t.Fatalf("seed forward_port: %v", err)
	}

	used, err := r.GetUsedPortsOnNodeAsMap(9)
	if err != nil {
		t.Fatalf("GetUsedPortsOnNodeAsMap: %v", err)
	}
	if !used[44322] {
		t.Fatalf("expected port 44322 to be marked used, map=%v", used)
	}
}
