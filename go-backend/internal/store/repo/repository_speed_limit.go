package repo

import (
	"database/sql"
	"errors"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

func (r *Repository) ListSpeedLimits() ([]model.SpeedLimit, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var items []model.SpeedLimit
	if err := r.db.Order("id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	if items == nil {
		items = make([]model.SpeedLimit, 0)
	}
	return items, nil
}

func (r *Repository) GetSpeedLimitByID(id int64) (*model.SpeedLimit, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var item model.SpeedLimit
	err := r.db.Where("id = ?", id).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (r *Repository) SpeedLimitExists(id int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	var count int64
	if err := r.db.Model(&model.SpeedLimit{}).Where("id = ?", id).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *Repository) SpeedLimitNameExists(name string, excludeID int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	q := r.db.Model(&model.SpeedLimit{}).Where("name = ?", name)
	if excludeID > 0 {
		q = q.Where("id != ?", excludeID)
	}
	var count int64
	if err := q.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *Repository) CreateSpeedLimit(name string, speed int, status int, now int64) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("repository not initialized")
	}
	row := model.SpeedLimit{
		Name:        name,
		Speed:       speed,
		CreatedTime: now,
		UpdatedTime: sql.NullInt64{Int64: now, Valid: true},
		Status:      status,
	}
	if err := r.db.Create(&row).Error; err != nil {
		return 0, err
	}
	return row.ID, nil
}

func (r *Repository) UpdateSpeedLimit(id int64, name string, speed int, status int, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.SpeedLimit{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"name":         name,
			"speed":        speed,
			"status":       status,
			"updated_time": sql.NullInt64{Int64: now, Valid: true},
		}).Error
}

func (r *Repository) DeleteSpeedLimit(id int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Where("id = ?", id).Delete(&model.SpeedLimit{}).Error
}

func (r *Repository) CountSpeedLimitUsage(id int64) (int64, int64, error) {
	if r == nil || r.db == nil {
		return 0, 0, errors.New("repository not initialized")
	}
	var utCount int64
	if err := r.db.Model(&model.UserTunnel{}).Where("speed_id = ?", id).Count(&utCount).Error; err != nil {
		return 0, 0, err
	}
	var fwdCount int64
	if err := r.db.Model(&model.Forward{}).Where("speed_id = ? OR ip_speed_id = ?", id, id).Count(&fwdCount).Error; err != nil {
		return 0, 0, err
	}
	return utCount, fwdCount, nil
}

func (r *Repository) CountSpeedLimitUsageMap() (map[int64]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	type row struct {
		SpeedID int64 `gorm:"column:speed_id"`
		Cnt     int64 `gorm:"column:cnt"`
	}
	out := make(map[int64]int64)
	var utRows []row
	if err := r.db.Model(&model.UserTunnel{}).
		Select("speed_id, COUNT(*) AS cnt").
		Where("speed_id IS NOT NULL AND speed_id > 0").
		Group("speed_id").
		Scan(&utRows).Error; err != nil {
		return nil, err
	}
	for _, rw := range utRows {
		out[rw.SpeedID] += rw.Cnt
	}
	var fwdRows []row
	if err := r.db.Model(&model.Forward{}).
		Select("speed_id, COUNT(*) AS cnt").
		Where("speed_id IS NOT NULL AND speed_id > 0").
		Group("speed_id").
		Scan(&fwdRows).Error; err != nil {
		return nil, err
	}
	for _, rw := range fwdRows {
		out[rw.SpeedID] += rw.Cnt
	}
	return out, nil
}

// ListForwardsUsingSpeedLimit returns all forwards whose effective speed limit
// references speedID (either via forward.speed_id or user_tunnel.speed_id).
func (r *Repository) ListForwardsUsingSpeedLimit(speedID int64) ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var forwards []model.Forward
	err := r.db.Model(&model.Forward{}).
		Select("DISTINCT forward.*").
		Joins("LEFT JOIN user_tunnel ON user_tunnel.user_id = forward.user_id AND user_tunnel.tunnel_id = forward.tunnel_id").
		Where("forward.speed_id = ? OR ((forward.speed_id IS NULL OR forward.speed_id <= 0) AND user_tunnel.speed_id = ?)", speedID, speedID).
		Order("forward.id ASC").
		Find(&forwards).Error
	if err != nil {
		return nil, err
	}
	out := make([]model.ForwardRecord, 0, len(forwards))
	for _, f := range forwards {
		out = append(out, mapForwardToRecord(f))
	}
	return out, nil
}

// ListEntryNodeIDsUsingSpeedLimit returns distinct entry node IDs running
// non-realm forwards that reference speedID.
func (r *Repository) ListEntryNodeIDsUsingSpeedLimit(speedID int64) ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var nodeIDs []int64
	err := r.db.Model(&model.ForwardPort{}).
		Select("DISTINCT forward_port.node_id").
		Joins("INNER JOIN forward ON forward.id = forward_port.forward_id").
		Joins("LEFT JOIN tunnel ON tunnel.id = forward.tunnel_id").
		Joins("LEFT JOIN user_tunnel ON user_tunnel.user_id = forward.user_id AND user_tunnel.tunnel_id = forward.tunnel_id").
		Where("(forward.speed_id = ? OR ((forward.speed_id IS NULL OR forward.speed_id <= 0) AND user_tunnel.speed_id = ?)) AND COALESCE(tunnel.engine, '') != 'realm'", speedID, speedID).
		Order("forward_port.node_id ASC").
		Pluck("forward_port.node_id", &nodeIDs).Error
	if err != nil {
		return nil, err
	}
	return nodeIDs, nil
}

func (r *Repository) ListForwardsByUserTunnel(userID, tunnelID int64) ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []model.Forward
	if err := r.db.Where("user_id = ? AND tunnel_id = ?", userID, tunnelID).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]model.ForwardRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapForwardToRecord(row))
	}
	return out, nil
}

func (r *Repository) ListOnlineNodeIDs() ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ids []int64
	if err := r.db.Model(&model.Node{}).Where("status = 1").Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}
