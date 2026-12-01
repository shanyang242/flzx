package handler

import (
	"testing"

	"go-backend/internal/store/repo"
)

func TestSetNodeNftError(t *testing.T) {
	r, err := repo.Open(t.TempDir() + "/node-nft.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	id := seedRelayTargetNode(t, r, "lxc", "198.51.100.7")

	msg := "本机没有 nftables 权限（常见于 LXC、OpenVZ 等容器）"
	if changed, err := r.SetNodeNftError(id, msg); err != nil || !changed {
		t.Fatalf("first report must change the node: %v %v", changed, err)
	}
	if changed, _ := r.SetNodeNftError(id, msg); changed {
		t.Fatal("the same report must not count as a change")
	}
	node, _ := r.GetNodeByID(id)
	if node == nil || node.NftError != msg {
		t.Fatalf("nft error not stored: %+v", node)
	}
	items, err := r.ListNodes()
	if err != nil || len(items) != 1 || items[0]["nftError"] != msg {
		t.Fatalf("node list must expose nftError: %v %v", items, err)
	}
	if _, err := r.SetNodeNftError(id, ""); err != nil {
		t.Fatal(err)
	}
	if node, _ = r.GetNodeByID(id); node.NftError != "" {
		t.Fatalf("nft error not cleared: %q", node.NftError)
	}
}
