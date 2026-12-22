package repo

import (
	"errors"

	"go-backend/internal/store/model"

	"gorm.io/gorm"
)

type ForwardOrderUpdate struct {
	ID  int64 `json:"id"`
	Inx int   `json:"inx"`
}

// ForwardMoveItem identifies a rule in the requested final order. The client
// supplies its original index, never a destination for an unrelated rule.
type ForwardMoveItem struct {
	ID          int64 `json:"id"`
	ExpectedInx *int  `json:"expectedInx"`
}

var (
	ErrForwardOrderForbidden = errors.New("无权修改该转发的排序")
	ErrForwardOrderConflict  = errors.New("规则顺序已变化，请刷新后重新排序")
	ErrForwardMoveInvalid    = errors.New("排序需提供至少两条不同的规则及原序号")
)

func (r *Repository) UpdateForwardOrdersForActor(items []ForwardOrderUpdate, userID int64, role int, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		return writeForwardOrder(tx, items, userID, role, now)
	})
}

func (r *Repository) MoveForwardsForActor(move []ForwardMoveItem, userID int64, role int, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	if len(move) < 2 {
		return ErrForwardMoveInvalid
	}
	expected := make(map[int64]int, len(move))
	for _, item := range move {
		if _, duplicate := expected[item.ID]; duplicate || item.ID <= 0 || item.ExpectedInx == nil {
			return ErrForwardMoveInvalid
		}
		expected[item.ID] = *item.ExpectedInx
	}

	return r.db.Transaction(func(tx *gorm.DB) error {
		// Read only ordering metadata, inside the transaction. Hidden rules may
		// have moved since the page loaded and must retain their current slots.
		var rows []struct {
			ID     int64
			UserID int64
			Inx    int
		}
		query := tx.Model(&model.Forward{}).Select("id, user_id, inx").Order("inx, id")
		if role != 0 {
			query = query.Where("user_id = ?", userID)
		}
		if err := query.Find(&rows).Error; err != nil {
			return err
		}

		owners := make(map[int64]bool)
		found := 0
		for _, row := range rows {
			if want, ok := expected[row.ID]; ok {
				if row.Inx != want {
					return ErrForwardOrderConflict
				}
				owners[row.UserID] = true
				found++
			}
		}
		if found != len(move) {
			return ErrForwardOrderForbidden
		}

		// A tied index is sorted by id. Renumber only if that tie would undo
		// the move, and never renumber an uninvolved user's rules.
		slots := make([]ForwardOrderUpdate, 0, len(move))
		next := 0
		renumber := false
		for _, row := range rows {
			if !owners[row.UserID] {
				continue
			}
			id := row.ID
			if _, moved := expected[id]; moved {
				id = move[next].ID
				next++
			}
			if n := len(slots); n > 0 && slots[n-1].Inx == row.Inx && slots[n-1].ID > id {
				renumber = true
			}
			slots = append(slots, ForwardOrderUpdate{ID: id, Inx: row.Inx})
		}
		changes := make([]ForwardOrderUpdate, 0, len(move))
		for i, slot := range slots {
			old, moved := expected[slot.ID]
			if !moved {
				old = slot.Inx
			}
			if renumber {
				slot.Inx = i
			}
			if slot.Inx != old {
				changes = append(changes, slot)
			}
		}
		return writeForwardOrder(tx, changes, userID, role, now)
	})
}

func writeForwardOrder(tx *gorm.DB, items []ForwardOrderUpdate, userID int64, role int, now int64) error {
	for _, item := range items {
		query := tx.Model(&model.Forward{}).Where("id = ?", item.ID)
		if role != 0 {
			query = query.Where("user_id = ?", userID)
		}
		result := query.Updates(map[string]interface{}{"inx": item.Inx, "updated_time": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrForwardOrderForbidden
		}
	}
	return nil
}
