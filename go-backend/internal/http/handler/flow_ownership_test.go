package handler

import (
	"go-backend/internal/store/model"
	"testing"
	"time"
)

func TestFlowOwnershipLocalForwardRequiresReportingNode(t *testing.T) {
	a := newCleanupAgent(t)
	if err := a.h.repo.DB().Create(&model.Forward{ID: 70, UserID: 1, UserName: "local", Name: "local", TunnelID: 9, RemoteAddr: "127.0.0.1:80", Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.h.repo.DB().Create(&model.ForwardPort{ForwardID: 70, NodeID: 2, Port: 32000}).Error; err != nil {
		t.Fatal(err)
	}
	metas, err := a.h.repo.GetFlowUploadForwardMetas([]int64{70})
	if err != nil {
		t.Fatal(err)
	}
	for _, nodeID := range []int64{1, 2} {
		batch := a.h.buildNodeFlowUploadBatch(nodeID, []flowItem{{N: "70_1_0_tcp", U: 120, D: 80}}, metas)
		a.h.applyFlowUploadBatch(nodeID, batch, time.Now())
		var forward model.Forward
		if err := a.h.repo.DB().First(&forward, 70).Error; err != nil {
			t.Fatal(err)
		}
		want := int64(0)
		if nodeID == 2 {
			// Both directions count; there is no billing direction any more.
			want = 200
		}
		if forward.InFlow+forward.OutFlow != want {
			t.Fatalf("node %d local traffic=%d want=%d", nodeID, forward.InFlow+forward.OutFlow, want)
		}
	}
}
