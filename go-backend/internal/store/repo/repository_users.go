package repo

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"go-backend/internal/store/model"
)

// ─── User Queries ────────────────────────────────────────────────────

func (r *Repository) GetUserByUsername(username string) (*model.User, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var user model.User
	err := r.db.Where(`"user" = ?`, username).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *Repository) GetUserByID(id int64) (*model.User, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var user model.User
	err := r.db.Where("id = ?", id).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *Repository) UsernameExistsExceptID(username string, exceptID int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	var count int64
	err := r.db.Model(&model.User{}).Where(`"user" = ? AND id != ?`, username, exceptID).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

var ErrCredentialsChanged = errors.New("账号凭据已更新，请重新登录")

// Keep the millisecond timestamp for existing sessions, advancing even on a
// same-millisecond write or a backwards clock adjustment.
func nextCredentialVersion(now int64) any {
	return gorm.Expr("MAX(COALESCE(password_changed_at, 0) + 1, ?)", now)
}

func (r *Repository) UpdateUserNameAndPassword(userID int64, username, passwordHash string, now, expectedVersion int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	if err := r.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.User{}).Where("id = ? AND COALESCE(password_changed_at, 0) = ?", userID, expectedVersion).Updates(map[string]interface{}{
			"user":                 username,
			"pwd":                  passwordHash,
			"password_changed_at":  nextCredentialVersion(now),
			"must_change_password": 0,
			"updated_time":         now,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrCredentialsChanged
		}
		if err := tx.Where("user_id = ?", userID).Delete(&model.BrowserSession{}).Error; err != nil {
			return err
		}
		return tx.Model(&model.Forward{}).Where("user_id = ? AND user_name <> ?", userID, username).Update("user_name", username).Error
	}); err != nil {
		return err
	}
	if userID == 1 {
		r.ClearInitialAdminCredentialsFile()
	}
	return nil
}

func (r *Repository) RequirePasswordChangeAtVersion(userID, expectedVersion int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	res := r.db.Model(&model.User{}).Where("id = ? AND COALESCE(password_changed_at, 0) = ?", userID, expectedVersion).Update("must_change_password", 1)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrCredentialsChanged
	}
	return nil
}

func (r *Repository) SetUserMustChangePassword(userID int64, mustChange bool) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	val := 0
	if mustChange {
		val = 1
	}
	return r.db.Model(&model.User{}).Where("id = ?", userID).Update("must_change_password", val).Error
}

// ─── User Package Queries ────────────────────────────────────────────

func (r *Repository) GetUserPackageTunnels(userID int64) ([]model.UserTunnelDetail, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var items []model.UserTunnelDetail
	err := r.db.Model(&model.UserTunnel{}).
		Select("user_tunnel.id, user_tunnel.user_id, user_tunnel.tunnel_id, tunnel.name AS tunnel_name, user_tunnel.status, tunnel.flow AS tunnel_flow, user_tunnel.flow, user_tunnel.flow_mib, user_tunnel.in_flow, user_tunnel.out_flow, user_tunnel.num, user_tunnel.flow_reset_time, user_tunnel.exp_time").
		Joins("LEFT JOIN tunnel ON tunnel.id = user_tunnel.tunnel_id").
		Where("user_tunnel.user_id = ?", userID).
		Order("user_tunnel.id ASC").
		Find(&items).Error
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = make([]model.UserTunnelDetail, 0)
	}
	return items, nil
}

func (r *Repository) GetUserTunnelByID(id int64) (*model.UserTunnel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ut model.UserTunnel
	err := r.db.Where("id = ?", id).First(&ut).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ut, nil
}

func (r *Repository) GetUserTunnelByUserAndTunnel(userID, tunnelID int64) (*model.UserTunnel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ut model.UserTunnel
	err := r.db.Where("user_id = ? AND tunnel_id = ?", userID, tunnelID).Order("id ASC").First(&ut).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ut, nil
}

func (r *Repository) CreateUserTunnel(ut *model.UserTunnel) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("repository not initialized")
	}
	if ut == nil {
		return 0, errors.New("invalid user tunnel")
	}
	if err := r.db.Create(ut).Error; err != nil {
		return 0, err
	}
	return ut.ID, nil
}

func (r *Repository) UpdateUserTunnel(grant *model.UserTunnel) error {
	return r.db.Model(grant).
		Select("flow", "flow_mib", "flow_reset_time", "exp_time", "num", "status").
		Updates(grant).Error
}

func (r *Repository) DeleteUserTunnel(id int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		var grant model.UserTunnel
		if err := tx.First(&grant, id).Error; err != nil {
			return err
		}
		if grant.UserID <= 0 || grant.TunnelID <= 0 {
			return errors.New("隧道授权无效")
		}
		if err := deleteTunnelForwardsTx(tx, grant.TunnelID, grant.UserID); err != nil {
			return err
		}
		return tx.Delete(&grant).Error
	})
}

func (r *Repository) ResetUserTunnelFlow(id int64, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.UserTunnel{}).Where("id = ?", id).Updates(map[string]interface{}{
		"in_flow":       0,
		"out_flow":      0,
		"flow_reset_at": now,
	}).Error
}

func (r *Repository) CountForwardsByUserAndTunnel(userID, tunnelID int64) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("repository not initialized")
	}
	var count int64
	if err := r.db.Model(&model.Forward{}).Where("user_id = ? AND tunnel_id = ?", userID, tunnelID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (r *Repository) CountForwardsByUserTunnelMap(userID int64) (map[int64]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	type row struct {
		TunnelID int64 `gorm:"column:tunnel_id"`
		Cnt      int64 `gorm:"column:cnt"`
	}
	var rows []row
	if err := r.db.Model(&model.Forward{}).
		Select("tunnel_id, COUNT(*) AS cnt").
		Where("user_id = ?", userID).
		Group("tunnel_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, rw := range rows {
		out[rw.TunnelID] = rw.Cnt
	}
	return out, nil
}

func (r *Repository) ListQuotaPausedForwardsByUserTunnel(userID, tunnelID int64) ([]model.ForwardRecord, error) {
	var rows []model.Forward
	query := r.db.Where("user_id = ? AND pause_reason = ? AND (status = 0 OR pause_pending = 1)", userID, model.ForwardPauseReasonQuota)
	if tunnelID != 0 {
		query = query.Where("tunnel_id = ?", tunnelID)
	}
	if err := query.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(rows), nil
}

// QueueExpiredForwardResumes runs in the renewal transaction. The caller
// rechecks both account and grant limits before applying changes to nodes.
func (r *Repository) QueueExpiredForwardResumes(userID, tunnelID, now int64) ([]model.ForwardRecord, error) {
	var rows []model.Forward
	query := r.db.Model(&rows).Clauses(clause.Returning{}).
		Where("user_id = ? AND pause_reason = ? AND (status = 0 OR pause_pending = 1)", userID, model.ForwardPauseReasonExpired)
	if tunnelID != 0 {
		query = query.Where("tunnel_id = ?", tunnelID)
	}
	if err := query.Updates(map[string]any{
		"status": 0, "pause_pending": 0, "resume_pending": 1, "updated_time": now,
	}).Error; err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(rows), nil
}

func (r *Repository) ListPendingPauseForwards() ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []model.Forward
	if err := r.db.Where("pause_pending = 1").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(rows), nil
}

func (r *Repository) ListPendingResumeForwards() ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []model.Forward
	reasons := []string{model.ForwardPauseReasonQuota, model.ForwardPauseReasonExpired}
	if err := r.db.Where("status = 0 AND resume_pending = 1 AND pause_reason IN ?", reasons).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(rows), nil
}

func (r *Repository) ListExpiredUserTunnelsWithActiveForwards(nowMs int64) ([]model.ExpiredUserTunnel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []model.ExpiredUserTunnel
	err := r.db.Model(&model.UserTunnel{}).
		Select("DISTINCT user_tunnel.id, user_tunnel.user_id, user_tunnel.tunnel_id, user_tunnel.status").
		Joins("INNER JOIN \"user\" ON \"user\".id = user_tunnel.user_id AND \"user\".role_id != 0").
		Joins("INNER JOIN forward ON forward.user_id = user_tunnel.user_id AND forward.tunnel_id = user_tunnel.tunnel_id AND (forward.status = 1 OR forward.resume_pending = 1)").
		Where("(user_tunnel.exp_time > 0 AND user_tunnel.exp_time <= ?) OR user_tunnel.status != 1", nowMs).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *Repository) ListUsers() ([]model.User, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var users []model.User
	if err := r.db.Order("role_id ASC, id ASC").Find(&users).Error; err != nil {
		return nil, err
	}
	if users == nil {
		users = make([]model.User, 0)
	}
	return users, nil
}

func (r *Repository) UpdateUser(id int64, username, pwdHash string, expTime, flow, flowMiB, flowResetTime int64, num, status int, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	updates := map[string]interface{}{
		"user":            username,
		"exp_time":        expTime,
		"flow":            flow,
		"flow_mib":        flowMiB,
		"flow_reset_time": flowResetTime,
		"num":             num,
		"status":          status,
		"updated_time":    now,
	}
	if status != 1 {
		updates["password_changed_at"] = nextCredentialVersion(now)
	}
	if pwdHash != "" {
		updates["pwd"] = pwdHash
		updates["password_changed_at"] = nextCredentialVersion(now)
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.User{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if pwdHash != "" || status != 1 {
			if err := tx.Where("user_id = ?", id).Delete(&model.BrowserSession{}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&model.Forward{}).Where("user_id = ? AND user_name <> ?", id, username).Update("user_name", username).Error
	})
}

func (r *Repository) ResetUserFlow(id int64, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.User{}).Where("id = ?", id).Updates(map[string]interface{}{
		"in_flow":       0,
		"out_flow":      0,
		"flow_reset_at": now,
		"updated_time":  now,
	}).Error
}

// DeleteUserCascade returns only this user's affected nodes, for dispatch
// after commit. Keep port snapshots, accounting and the user in one transaction.
func (r *Repository) DeleteUserCascade(id int64) ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var nodeIDs []int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		owned := tx.Where("user_id = ?", id)
		ids := owned.Session(&gorm.Session{}).Model(&model.Forward{}).Select("id")
		if err := tx.Model(&model.ForwardPort{}).Where("forward_id IN (?)", ids).
			Distinct("node_id").Order("node_id").Pluck("node_id", &nodeIDs).Error; err != nil {
			return err
		}
		if err := queueForwardCleanupTx(tx, ids); err != nil {
			return err
		}
		if err := tx.Model(&model.PendingForwardCleanup{}).Where("previous_user_id = ?", id).Update("previous_user_id", 0).Error; err != nil {
			return err
		}
		if err := deleteForwardRowsTx(tx, owned); err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&model.UserTunnel{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&model.StatisticsFlow{}).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&model.BrowserSession{}).Error; err != nil {
			return err
		}
		if err := deleteFactor(tx, id); err != nil {
			return err
		}
		result := tx.Where("id = ? AND role_id <> 0", id).Delete(&model.User{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("用户不存在或已变更")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return nodeIDs, nil
}

func (r *Repository) CountForwardsByUser(userID int64) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("repository not initialized")
	}
	var count int64
	if err := r.db.Model(&model.Forward{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
		return 0, err
	}
	return count, nil
}

func (r *Repository) CountForwardsByUserMap() (map[int64]int, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	type row struct {
		UserID int64
		Cnt    int
	}
	var rows []row
	if err := r.db.Model(&model.Forward{}).Select("user_id, COUNT(*) AS cnt").Group("user_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(rows))
	for _, rw := range rows {
		out[rw.UserID] = rw.Cnt
	}
	return out, nil
}

func (r *Repository) ListUserTunnelIDsMap() (map[int64][]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []struct {
		UserID   int64
		TunnelID int64
	}
	if err := r.db.Model(&model.UserTunnel{}).Select("user_id, tunnel_id").Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64][]int64)
	for _, rw := range rows {
		out[rw.UserID] = append(out[rw.UserID], rw.TunnelID)
	}
	return out, nil
}

func (r *Repository) ReplaceUserTunnels(userID int64, tunnelIDs []int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	want := make(map[int64]bool, len(tunnelIDs))
	dedup := make([]int64, 0, len(tunnelIDs))
	for _, tid := range tunnelIDs {
		if tid > 0 && !want[tid] {
			want[tid] = true
			dedup = append(dedup, tid)
		}
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		var existing []model.UserTunnel
		if err := tx.Where("user_id = ?", userID).Find(&existing).Error; err != nil {
			return err
		}
		have := make(map[int64]model.UserTunnel, len(existing))
		for _, ut := range existing {
			have[ut.TunnelID] = ut
			if !want[ut.TunnelID] {
				ids := tx.Model(&model.Forward{}).Select("id").Where("tunnel_id = ? AND user_id = ?", ut.TunnelID, userID)
				if err := queueForwardAccountingTx(tx, ids); err != nil {
					return err
				}
				if err := tx.Model(&model.Forward{}).
					Where("tunnel_id = ? AND user_id = ? AND (status = 1 OR pause_pending <> 0 OR resume_pending <> 0)", ut.TunnelID, userID).
					Updates(map[string]any{"status": 0, "pause_reason": model.ForwardPauseReasonDisabled,
						"pause_pending": 0, "resume_pending": 0, "updated_time": time.Now().UnixMilli()}).Error; err != nil {
					return err
				}
				if err := tx.Where("id = ?", ut.ID).Delete(&model.UserTunnel{}).Error; err != nil {
					return err
				}
			}
		}
		toAdd := make([]int64, 0, len(dedup))
		for _, tid := range dedup {
			if _, ok := have[tid]; !ok {
				toAdd = append(toAdd, tid)
			}
		}
		if len(toAdd) > 0 {
			var existingTunnels int64
			if err := tx.Model(&model.Tunnel{}).Where("id IN ?", toAdd).Count(&existingTunnels).Error; err != nil {
				return err
			}
			if existingTunnels != int64(len(toAdd)) {
				return ErrTunnelNotFound
			}
		}
		for _, tid := range toAdd {
			row := model.UserTunnel{
				UserID:        userID,
				TunnelID:      tid,
				Num:           0,
				Flow:          0,
				FlowMiB:       0,
				InFlow:        0,
				OutFlow:       0,
				FlowResetTime: 0,
				ExpTime:       0,
				Status:        1,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func forwardRecordsFromModels(forwards []model.Forward) []model.ForwardRecord {
	rows := make([]model.ForwardRecord, len(forwards))
	for i := range forwards {
		rows[i] = mapForwardToRecord(forwards[i])
	}
	return rows
}

func mapForwardToRecord(f model.Forward) model.ForwardRecord {
	proxyProtocolReceive, proxyProtocolSend := NormalizeForwardProxyProtocol(f.ProxyProtocol, f.ProxyProtocolReceive, f.ProxyProtocolSend)
	return model.ForwardRecord{
		ID:                   f.ID,
		UserID:               f.UserID,
		UserName:             f.UserName,
		Name:                 f.Name,
		TunnelID:             f.TunnelID,
		RemoteAddr:           f.RemoteAddr,
		Strategy:             defaultString(f.Strategy, "round"),
		Status:               f.Status,
		PauseReason:          f.PauseReason,
		PausePending:         f.PausePending,
		ResumePending:        f.ResumePending,
		ProxyProtocol:        f.ProxyProtocol,
		ProxyProtocolReceive: proxyProtocolReceive,
		ProxyProtocolSend:    proxyProtocolSend,
	}
}

func (r *Repository) ListForwardIDsByUser(userID int64) ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ids []int64
	err := r.db.Model(&model.Forward{}).Where("user_id = ?", userID).Order("id ASC").Pluck("id", &ids).Error
	return ids, err
}

func (r *Repository) ListExpiredUsersWithActiveForwards(nowMs int64) ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var userIDs []int64
	err := r.db.Model(&model.User{}).
		Select("DISTINCT \"user\".id").
		Joins("INNER JOIN forward ON forward.user_id = \"user\".id AND (forward.status = 1 OR forward.resume_pending = 1)").
		Where("\"user\".role_id != 0 AND \"user\".exp_time > 0 AND \"user\".exp_time <= ?", nowMs).
		Pluck("id", &userIDs).Error
	if err != nil {
		return nil, err
	}
	return userIDs, nil
}
