package repo

import (
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func TestTrafficLimitMiBInheritedByUserTunnelGrant(t *testing.T) {
	source, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	now := time.Now().UnixMilli()
	userID, err := source.CreateUser("mib-user", "hash", 1, now+86400000, 1, 1, 10, 1, 0, now, 500)
	if err != nil {
		t.Fatal(err)
	}
	tunnel := model.Tunnel{Name: "mib-tunnel", TrafficRatio: 1, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: now, UpdatedTime: now, Status: 1, Inx: 1}
	if err := source.DB().Create(&tunnel).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := source.EnsureUserTunnelGrant(userID, tunnel.ID); err != nil {
		t.Fatal(err)
	}
	grants, err := source.GetUserPackageTunnels(userID)
	if err != nil || len(grants) != 1 || grants[0].FlowMiB != 500 {
		t.Fatalf("inherited tunnel quota = %+v, err = %v", grants, err)
	}
}
