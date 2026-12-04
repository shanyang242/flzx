package repo

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestUpsertConfigsRollsBackOnSecondDatabaseWriteFailure(t *testing.T) {
	r, err := Open(t.TempDir() + "/configs.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if err := r.UpsertConfigs(map[string]string{"first": "old", "second": "old"}, 1); err != nil {
		t.Fatal(err)
	}
	writes := 0
	if err := r.DB().Callback().Create().Before("gorm:create").Register("review:fail_second", func(tx *gorm.DB) {
		writes++
		if writes == 2 {
			tx.AddError(errors.New("simulated write failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertConfigs(map[string]string{"first": "new", "second": "new"}, 2); err == nil {
		t.Fatal("expected database failure")
	}
	if writes != 2 {
		t.Fatalf("expected second write failure, got %d writes", writes)
	}
	for _, name := range []string{"first", "second"} {
		cfg, err := r.GetConfigByName(name)
		if err != nil || cfg == nil || cfg.Value != "old" || cfg.Time != 1 {
			t.Fatalf("partial config commit: %+v %v", cfg, err)
		}
	}
}
