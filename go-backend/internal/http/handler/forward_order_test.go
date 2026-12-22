package handler

import (
	"slices"
	"testing"

	"go-backend/internal/authtest"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func TestForwardMovePreservesConcurrentAndHiddenOrders(t *testing.T) {
	router, _, r, secret := setupUsersTestRouter(t)
	seedSecurityUser(t, r)
	for _, f := range []model.Forward{
		{ID: 21, UserID: 2, Inx: -8}, {ID: 22, UserID: 2, Inx: -5},
		{ID: 23, UserID: 1, Inx: 7}, {ID: 24, UserID: 1, Inx: 30},
		{ID: 25, UserID: 1, Inx: 10},
	} {
		if err := r.DB().Create(&f).Error; err != nil {
			t.Fatal(err)
		}
	}
	admin, err := authtest.Session(r, 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	user, err := authtest.Session(r, 2, secret)
	if err != nil {
		t.Fatal(err)
	}
	check := func(token, body string, code int) {
		t.Helper()
		res := postRawJSON(t, router, token, "/api/v1/forward/update-order", body)
		if res.Code != code {
			t.Fatalf("%s: got %d %q, want %d", body, res.Code, res.Msg, code)
		}
	}
	// The admin loaded the page before the other user moved their own pair.
	check(user, `{"move":[{"id":22,"expectedInx":-5},{"id":21,"expectedInx":-8}]}`, 0)
	var before model.Forward
	if err := r.DB().First(&before, 22).Error; err != nil {
		t.Fatal(err)
	}
	const swap = `{"move":[{"id":24,"expectedInx":30},{"id":23,"expectedInx":7}]}`
	check(admin, swap, 0)
	check(admin, swap, 409)
	check(user, `{"move":[{"id":21,"expectedInx":-5},{"id":24,"expectedInx":7}]}`, 403)
	check(admin, `{"move":[{"id":23,"expectedInx":30},{"id":24,"expectedInx":8}]}`, 409)
	check(admin, `{"move":[{"id":23,"expectedInx":30},{"id":23,"expectedInx":30}]}`, -1)
	check(admin, `{"move":[{"id":23},{"id":24,"expectedInx":7}]}`, -1)
	check(admin, `{"move":[],"forwards":[{"id":21,"inx":99}]}`, -1)

	for id, inx := range map[int64]int{21: -5, 22: -8, 23: 30, 24: 7, 25: 10} {
		var f model.Forward
		if err := r.DB().First(&f, id).Error; err != nil {
			t.Fatal(err)
		}
		if f.Inx != inx || (id == 25 && f.UpdatedTime != 0) || (id == 22 && f.UpdatedTime != before.UpdatedTime) {
			t.Fatalf("rule %d: inx=%d, updated=%d, want inx=%d without unrelated writes", id, f.Inx, f.UpdatedTime, inx)
		}
	}
}

func TestForwardMoveLargeListAndTiedPositions(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	token := mustConfigSession(t, r, 1)
	const path = "/api/v1/forward/update-order"
	const count = maxOrderItems + 1
	rows := make([]model.Forward, count)
	for i := range rows {
		rows[i] = model.Forward{ID: int64(i + 1), UserID: 1}
	}
	if err := r.DB().CreateInBatches(&rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	// Exercise both sides of the raw-write limit with real, authorized IDs.
	raw := make([]repo.ForwardOrderUpdate, count)
	for i, row := range rows {
		raw[i].ID = row.ID
	}
	if res := postJSON(t, router, token, path, map[string]any{"forwards": raw[:maxOrderItems]}); res.Code != 0 {
		t.Fatalf("direct update at the limit: %+v", res)
	}
	if res := postJSON(t, router, token, path, map[string]any{"forwards": raw}); res.Code != -1 {
		t.Fatalf("expected oversized direct update rejection: %+v", res)
	}
	if res := postRawJSON(t, router, token, path, `{"move":[{"id":4,"expectedInx":0},{"id":2,"expectedInx":0}]}`); res.Code != 0 {
		t.Fatalf("filtered move: %+v", res)
	}
	var ordered []model.Forward
	if err := r.DB().Order("inx, id").Find(&ordered).Error; err != nil {
		t.Fatal(err)
	}
	if len(ordered) != count {
		t.Fatalf("got %d rules after move, want %d", len(ordered), count)
	}
	for i, want := range []int64{1, 4, 3, 2, 5} {
		if ordered[i].ID != want {
			t.Fatalf("position %d: got %d, want %d", i, ordered[i].ID, want)
		}
	}
	// A single long drag must be atomic even across the direct-write limit.
	ordered = append(ordered[1:], ordered[0])
	move := make([]map[string]any, count)
	want := make([]int64, count)
	for i, f := range ordered {
		move[i] = map[string]any{"id": f.ID, "expectedInx": f.Inx}
		want[i] = f.ID
	}
	if res := postJSON(t, router, token, path, map[string]any{"move": move}); res.Code != 0 {
		t.Fatalf("long drag: %+v", res)
	}
	var got []int64
	if err := r.DB().Model(&model.Forward{}).Order("inx, id").Pluck("id", &got).Error; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatal("persisted order differs from drag result")
	}
}
