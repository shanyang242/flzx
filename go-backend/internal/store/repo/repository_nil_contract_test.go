package repo

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

func TestUninitializedRepositoryReturnsSentinelWithoutPanic(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    *Repository
	}{
		{name: "nil receiver", r: nil},
		{name: "zero-value struct", r: &Repository{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.r

			// Lifecycle & metadata helpers must remain nil-safe without error.
			if r.DB() != nil {
				t.Fatal("expected DB() == nil")
			}
			if err := r.Close(); err != nil {
				t.Fatalf("Close() returned unexpected error: %v", err)
			}
			if txRepo := r.WithTx(nil); txRepo == nil {
				t.Fatal("WithTx(nil) returned nil")
			}
			if u, p, seeded := r.InitialAdminCredentials(); u != "" || p != "" || seeded {
				t.Fatalf("unexpected initial admin creds: %q %q %v", u, p, seeded)
			}
			if p := r.InitialAdminCredentialsPath(); p != "" {
				t.Fatalf("unexpected initial admin path: %q", p)
			}
			r.ClearInitialAdminCredentialsFile()

			// Non-error helpers return safe zero values.
			if got := r.GetUsernameByID(1); got != "" {
				t.Fatalf("GetUsernameByID=%q, want empty", got)
			}
			if got := r.BeginTx(); got != nil {
				t.Fatalf("BeginTx=%v, want nil", got)
			}
			if got := r.NextIndex("forward"); got != 0 {
				t.Fatalf("NextIndex=%d, want 0", got)
			}
			if _, ok := r.BrowserClaims("hash"); ok {
				t.Fatal("BrowserClaims succeeded on uninitialized repository")
			}
			if r.UseTOTPStep(&model.TOTPFactor{UserID: 1}, 1) {
				t.Fatal("UseTOTPStep succeeded on uninitialized repository")
			}
			if r.UseRecovery(1, "digest") {
				t.Fatal("UseRecovery succeeded on uninitialized repository")
			}

			// Error-returning DB methods must return ErrRepositoryNotInitialized.
			checks := []struct {
				name string
				err  error
			}{
				{"ResetForwardFlow", r.ResetForwardFlow(20, 2000)},
				{"Transaction", r.Transaction(func(*Repository) error { return nil })},
				{"AdvanceNodeRenewalCycles", func() error { _, err := r.AdvanceNodeRenewalCycles(2000); return err }()},
				{"GetConfigByName", func() error { _, err := r.GetConfigByName("app_name"); return err }()},
				{"CreateBrowserSession", r.CreateBrowserSession(&model.BrowserSession{UserID: 1}, "")},
				{"ListBrowserSessions", func() error { _, err := r.ListBrowserSessions(1, 1, 1); return err }()},
				{"TouchBrowserSession", r.TouchBrowserSession("h", 1)},
				{"RevokeBrowserSession", r.RevokeBrowserSession(1, "h", "", false)},
				{"PruneBrowserSessions", r.PruneBrowserSessions(1)},
				{"GetTOTP", func() error { _, err := r.GetTOTP(1); return err }()},
				{"ReplaceTOTP", r.ReplaceTOTP(1, 1, "h", "nh", nil, nil)},
				{"RollMonthlyFlows", func() error { _, err := r.RollMonthlyFlows(time.Now()); return err }()},
				{"QueueForwardMigration", r.QueueForwardMigration(&model.ForwardRecord{ID: 1})},
				{"PendingForwardCleanupNodes", func() error { _, err := r.PendingForwardCleanupNodes(); return err }()},
				{"PendingForwardCleanups", func() error { _, err := r.PendingForwardCleanups(1); return err }()},
				{"FinishForwardCleanups", r.FinishForwardCleanups(1, 1)},
				{"NodeAccountingMetas", func() error { _, err := r.NodeAccountingMetas(1, []int64{1}); return err }()},
				{"PendingMigrationBound", func() error { _, err := r.PendingMigrationBound(1); return err }()},
				{"SettleMigrations", r.SettleMigrations(1, 0, "")},
				{"QueueKernelSettlement", r.QueueKernelSettlement(&model.PendingKernelSettlement{NodeID: 1})},
				{"ClaimKernelReceipt", func() error { _, err := r.ClaimKernelReceipt(1, "id"); return err }()},
				{"OldestKernelSettlement", func() error { _, err := r.OldestKernelSettlement(1); return err }()},
				{"FinishKernelSettlement", r.FinishKernelSettlement(1)},
				{"MarkForwardResumePending", r.MarkForwardResumePending(1, 1)},
				{"SetManualForwardStatus", r.SetManualForwardStatus(1, 1, 0, 1)},
				{"UpdateUserTunnel", r.UpdateUserTunnel(&model.UserTunnel{ID: 1})},
				{"ListQuotaPausedForwardsByUserTunnel", func() error { _, err := r.ListQuotaPausedForwardsByUserTunnel(1, 1); return err }()},
				{"QueueExpiredForwardResumes", func() error { _, err := r.QueueExpiredForwardResumes(1, 1, 1); return err }()},
				{"NextCounterSnapshot", func() error { _, err := r.NextCounterSnapshot(1, "nft"); return err }()},
				{"ApplyCounterSnapshot", func() error { _, err := r.ApplyCounterSnapshot(1, "nft", 1, "e", nil); return err }()},
				{"ListEnabledTunnelSummaries", func() error { _, err := r.ListEnabledTunnelSummaries(); return err }()},
			}
			for _, c := range checks {
				if !errors.Is(c.err, ErrRepositoryNotInitialized) {
					t.Errorf("%s: err=%v, want ErrRepositoryNotInitialized", c.name, c.err)
				}
				if c.err != nil && c.err.Error() != "repository not initialized" {
					t.Errorf("%s: err.Error()=%q, want %q", c.name, c.err.Error(), "repository not initialized")
				}
			}
		})
	}
}

func TestAllExportedRepositoryMethodsSafeWhenUninitialized(t *testing.T) {
	repoType := reflect.TypeOf((*Repository)(nil))
	gormDBType := reflect.TypeOf((*gorm.DB)(nil))
	errType := reflect.TypeOf((*error)(nil)).Elem()

	// Explicit *Tx methods operate on the caller-provided *gorm.DB rather than r.db.
	skipMethods := map[string]bool{
		"WithTx": true,
	}

	for _, receiver := range []struct {
		label string
		val   reflect.Value
	}{
		{"nil", reflect.ValueOf((*Repository)(nil))},
		{"zero", reflect.ValueOf(&Repository{})},
	} {
		for i := 0; i < repoType.NumMethod(); i++ {
			method := repoType.Method(i)
			if skipMethods[method.Name] {
				continue
			}
			// Skip explicit *Tx methods taking *gorm.DB as their first argument.
			if method.Type.NumIn() >= 2 && method.Type.In(1) == gormDBType {
				continue
			}

			args := make([]reflect.Value, method.Type.NumIn())
			args[0] = receiver.val
			for j := 1; j < method.Type.NumIn(); j++ {
				args[j] = reflect.Zero(method.Type.In(j))
			}

			var results []reflect.Value
			var panicVal any
			func() {
				defer func() { panicVal = recover() }()
				if method.Type.IsVariadic() {
					results = method.Func.CallSlice(args)
				} else {
					results = method.Func.Call(args)
				}
			}()
			if panicVal != nil {
				t.Errorf("%s.%s panicked: %v", receiver.label, method.Name, panicVal)
				continue
			}

			if method.Name == "Close" || method.Type.NumOut() == 0 {
				continue
			}
			lastOut := method.Type.Out(method.Type.NumOut() - 1)
			if !lastOut.Implements(errType) {
				continue
			}
			errVal := results[len(results)-1].Interface()
			err, _ := errVal.(error)
			if !errors.Is(err, ErrRepositoryNotInitialized) {
				t.Errorf("%s.%s returned err=%v, want ErrRepositoryNotInitialized", receiver.label, method.Name, err)
			}
		}
	}
}
