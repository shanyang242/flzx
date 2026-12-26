package repo

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	gsqlite "github.com/glebarez/sqlite"
	"go-backend/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFreshSchemaRefusesUnversionedNodeWithoutChangingIt(t *testing.T) {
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

	if err := initializeSchema(db); !errors.Is(err, ErrIncompatibleSchema) {
		t.Fatalf("expected incompatible schema, got %v", err)
	}
	if db.Migrator().HasColumn(&model.Node{}, "nft_error") || db.Migrator().HasTable(&model.User{}) {
		t.Fatal("an unversioned database was modified")
	}
}

func TestOpenPreservesUnsupportedForwardDatabase(t *testing.T) {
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

	if r, err := Open(dbPath); !errors.Is(err, ErrIncompatibleSchema) {
		if r != nil {
			_ = r.Close()
		}
		t.Fatalf("expected incompatible schema, got %v", err)
	}
	check, err := gorm.Open(gsqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := check.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var name string
	if err := check.Raw("SELECT name FROM forward WHERE id=1").Scan(&name).Error; err != nil || name != "legacy-forward" || check.Migrator().HasColumn(&model.Forward{}, "raw_in_flow") {
		t.Fatalf("existing data or schema modified: name=%q err=%v", name, err)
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
		"browser_session",
		"chain_tunnel",
		"counter_epoch",
		"counter_stream",
		"forward",
		"forward_port",
		"login_event",
		"nft_counter_state",
		"node",
		"node_kernel",
		"node_uninstall",
		"pending_forward_cleanup",
		"pending_kernel_settlement",
		"recovery_code",
		"schema_version",
		"statistics_flow",
		"telegram_settings",
		"totp_factor",
		"tunnel",
		"user",
		"user_tunnel",
		"vite_config",
	}
	if !slices.Equal(tables, want) {
		t.Fatalf("tables = %v, want %v", tables, want)
	}
}

func TestTelegramReportMigrationPreservesChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telegram-upgrade.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an existing v12 channel without report and operational alert fields.
	if err := r.DB().Exec("INSERT INTO telegram_settings(id,revision,enabled,chat_id,encrypted_token,success) VALUES(1,9,1,'-10',X'010203',1)").Error; err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"daily_report", "report_from", "report_day", "alerts", "incidents"} {
		if err := r.DB().Exec("ALTER TABLE telegram_settings DROP COLUMN " + column).Error; err != nil {
			t.Fatal(err)
		}
	}
	r.Close()
	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c, err := r.TelegramSettings()
	if err != nil || c.Revision != 9 || !c.Enabled || !c.Success || c.ChatID != "-10" || !slices.Equal(c.EncryptedToken, []byte{1, 2, 3}) ||
		c.DailyReport.Enabled || c.DailyReport.Time != "08:00" || c.DailyReport.Limit != 5 ||
		c.Alerts != (model.TelegramAlerts{}) || len(c.Incidents) != 0 {
		t.Fatalf("upgrade failed: %+v %v", c, err)
	}
	if ok, err := r.ClaimTelegramReport(8, "2026-12-26"); ok || err != nil {
		t.Fatal("claimed outdated revision", err)
	}
}

func TestOpenRestartsCurrentSchemaAndRejectsDifferentVersion(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "restart.db")
	r, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !r.DB().Migrator().HasColumn(&model.Node{}, "nft_error") {
		t.Fatal("new node table missing nft_error")
	}
	_ = r.Close()

	r, err = Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer r.Close()
	if !r.DB().Migrator().HasColumn(&model.Node{}, "nft_error") {
		t.Fatal("restart lost node.nft_error")
	}
	if err := r.CreateNode("n1", "secret", "203.0.113.1", "203.0.113.1", nil, "1000-2000", nil, nil, nil, nil, nil,
		0, 1, "[::]", "[::]", 0, nil); err != nil {
		t.Fatalf("create node: %v", err)
	}
	if err := r.DB().Exec("UPDATE schema_version SET version=?", currentSchemaVersion-1).Error; err != nil {
		t.Fatal(err)
	}
	if other, err := Open(dbPath); !errors.Is(err, ErrIncompatibleSchema) {
		if other != nil {
			_ = other.Close()
		}
		t.Fatalf("unsupported schema opened: %v", err)
	}
}

func TestUpgradeV12NodeProtocolBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "filter.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	n := model.Node{Name: "existing", ServerIP: "192.0.2.1", Secret: "fixture", Port: "10000"}
	if err := r.DB().Create(&n).Error; err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"block_http", "block_tls", "block_socks"} {
		if err := r.DB().Exec("ALTER TABLE node DROP COLUMN " + col).Error; err != nil {
			t.Fatal(err)
		}
	}
	r.Close()
	for i := 0; i < 2; i++ {
		r, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		got, err := r.GetNodeByID(n.ID)
		if err != nil || got == nil || got.Name != n.Name || got.BlockHTTP || got.BlockTLS || got.BlockSOCKS != (i == 1) {
			t.Fatalf("open %d: %+v %v", i, got, err)
		}
		if err := r.DB().Model(&n).Update("block_socks", true).Error; err != nil {
			t.Fatal(err)
		}
		r.Close()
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
	if err := r.DB().Exec("INSERT INTO forward_port(forward_id, node_id, port) VALUES(2, 9, 44322)").Error; err == nil {
		t.Fatal("two rules claimed the same node and port")
	}
	if err := r.DB().Exec("INSERT INTO forward_port(forward_id, node_id, port) VALUES(2, 10, 44322)").Error; err != nil {
		t.Fatalf("same port on different nodes must be allowed: %v", err)
	}

	used, err := r.GetUsedPortsOnNodeAsMap(9)
	if err != nil {
		t.Fatalf("GetUsedPortsOnNodeAsMap: %v", err)
	}
	if !used[44322] {
		t.Fatalf("expected port 44322 to be marked used, map=%v", used)
	}
}

func TestUpgradeV11WithBusinessRowsAndRevokedSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	db := r.DB()
	if err := db.Create(&model.Forward{UserID: 1, UserName: "tester", Name: "saved", TunnelID: 3, RemoteAddr: "192.0.2.1:80", CreatedTime: 1, UpdatedTime: 1, Status: 1, RawInFlow: 42, InFlow: 84}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropTable(&model.RecoveryCode{}, &model.TOTPFactor{}, &model.BrowserSession{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE schema_version SET version=11").Error; err != nil {
		t.Fatal(err)
	}
	r.Close()
	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var f model.Forward
	if err := r.DB().First(&f).Error; err != nil || f.Name != "saved" || f.InFlow != 84 || f.RawInFlow != 42 {
		t.Fatal("forward or accounting data changed")
	}
	for _, table := range []any{&model.TOTPFactor{}, &model.RecoveryCode{}, &model.BrowserSession{}} {
		if !r.DB().Migrator().HasTable(table) {
			t.Fatalf("missing %T", table)
		}
	}
	if err := r.DB().Create(&model.BrowserSession{Hash: "revoked", DeviceID: "test", UserID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.RevokeBrowserSession(1, "revoked", "", false); err != nil {
		t.Fatal(err)
	}
	r.Close()
	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var count int64
	if err := r.DB().Model(&model.BrowserSession{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("revoked session survived restart")
	}
}
