package repo

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"go-backend/internal/store/model"

	"gorm.io/gorm"
)

var (
	ErrForwardPortConflict = errors.New("入口端口已被其他转发占用")
	ErrNodeNotFound        = errors.New("服务器不存在")
	ErrTunnelNotFound      = errors.New("隧道不存在")
)

func optionalFlowMiB(values []int64) int64 {
	if len(values) > 0 {
		return values[0]
	}
	return 0
}

func (r *Repository) CreateUser(username, pwdHash string, roleID int, expTime, flow, flowResetTime int64, num, status int, now int64, flowMiB ...int64) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("repository not initialized")
	}
	user := model.User{
		User:              username,
		Pwd:               pwdHash,
		RoleID:            roleID,
		ExpTime:           expTime,
		Flow:              flow,
		FlowMiB:           optionalFlowMiB(flowMiB),
		InFlow:            0,
		OutFlow:           0,
		FlowResetTime:     flowResetTime,
		FlowResetAt:       now,
		Num:               num,
		CreatedTime:       now,
		UpdatedTime:       sql.NullInt64{Int64: now, Valid: true},
		Status:            status,
		PasswordChangedAt: now,
	}
	if err := r.db.Create(&user).Error; err != nil {
		return 0, err
	}
	return user.ID, nil
}

func (r *Repository) ResetForwardFlow(forwardID int64, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.Forward{}).
		Where("id = ?", forwardID).
		Updates(map[string]interface{}{
			"in_flow":      0,
			"out_flow":     0,
			"raw_in_flow":  0,
			"raw_out_flow": 0,
			"updated_time": now,
		}).Error
}

func (r *Repository) GetUsernameByID(userID int64) string {
	if r == nil || r.db == nil {
		return ""
	}
	var user model.User
	if err := r.db.Select("user").Where("id = ?", userID).First(&user).Error; err != nil {
		return ""
	}
	return user.User
}

func (r *Repository) CreateNode(name, secret, serverIP string, serverIPV4, serverIPV6, port, interfaceName, version, remark, expiryTime, renewalCycle interface{}, now int64, status int, tcpAddr, udpAddr string, inx int, extraIPs interface{}) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	node := model.Node{
		Name:          name,
		Remark:        nullStringFromInterface(remark),
		ExpiryTime:    nullInt64FromInterface(expiryTime),
		RenewalCycle:  nullStringFromInterface(renewalCycle),
		Secret:        secret,
		ServerIP:      serverIP,
		ServerIPV4:    nullStringFromInterface(serverIPV4),
		ServerIPV6:    nullStringFromInterface(serverIPV6),
		ExtraIPs:      nullStringFromInterface(extraIPs),
		Port:          stringFromInterface(port),
		InterfaceName: nullStringFromInterface(interfaceName),
		Version:       nullStringFromInterface(version),
		CreatedTime:   now,
		UpdatedTime:   sql.NullInt64{Int64: now, Valid: true},
		Status:        status,
		TCPListenAddr: tcpAddr,
		UDPListenAddr: udpAddr,
		Inx:           inx,
	}
	return r.db.Create(&node).Error
}

func (r *Repository) UpdateNode(id int64, name, serverIP string, serverIPV4, serverIPV6, port, interfaceName, extraIPs, remark, expiryTime, renewalCycle interface{}, tcpAddr, udpAddr string, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	updates := map[string]interface{}{
		"name":                      name,
		"remark":                    nullStringFromInterface(remark),
		"expiry_time":               nullInt64FromInterface(expiryTime),
		"renewal_cycle":             nullStringFromInterface(renewalCycle),
		"server_ip":                 serverIP,
		"server_ip_v4":              nullStringFromInterface(serverIPV4),
		"server_ip_v6":              nullStringFromInterface(serverIPV6),
		"extra_ips":                 nullStringFromInterface(extraIPs),
		"port":                      stringFromInterface(port),
		"interface_name":            nullStringFromInterface(interfaceName),
		"tcp_listen_addr":           tcpAddr,
		"udp_listen_addr":           udpAddr,
		"updated_time":              sql.NullInt64{Int64: now, Valid: true},
		"expiry_reminder_dismissed": 0,
	}
	return r.db.Model(&model.Node{}).
		Where("id = ?", id).
		Updates(updates).Error
}

func (r *Repository) RestoreNode(old *model.Node) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	if old == nil || old.ID <= 0 {
		return errors.New("invalid node snapshot")
	}
	updates := map[string]interface{}{
		"name":                      old.Name,
		"remark":                    old.Remark,
		"expiry_time":               old.ExpiryTime,
		"renewal_cycle":             old.RenewalCycle,
		"server_ip":                 old.ServerIP,
		"server_ip_v4":              old.ServerIPV4,
		"server_ip_v6":              old.ServerIPV6,
		"extra_ips":                 old.ExtraIPs,
		"port":                      old.Port,
		"interface_name":            old.InterfaceName,
		"tcp_listen_addr":           old.TCPListenAddr,
		"udp_listen_addr":           old.UDPListenAddr,
		"updated_time":              old.UpdatedTime,
		"expiry_reminder_dismissed": old.ExpiryReminderDismissed,
	}
	return r.db.Model(&model.Node{}).
		Where("id = ?", old.ID).
		Updates(updates).Error
}

func (r *Repository) GetNodeSecret(nodeID int64) (string, error) {
	if r == nil || r.db == nil {
		return "", errors.New("repository not initialized")
	}
	var node model.Node
	err := r.db.Select("secret").Where("id = ?", nodeID).First(&node).Error
	if err != nil {
		return "", normalizeNotFoundErr(err)
	}
	return node.Secret, nil
}

func (r *Repository) GetViteConfigValue(name string) (string, error) {
	if r == nil || r.db == nil {
		return "", errors.New("repository not initialized")
	}
	var cfg model.ViteConfig
	err := r.db.Select("value").Where("name = ?", name).First(&cfg).Error
	if err != nil {
		return "", normalizeNotFoundErr(err)
	}
	return cfg.Value, nil
}

type NodeOrderUpdate struct {
	ID  int64 `json:"id"`
	Inx int   `json:"inx"`
}

func (r *Repository) UpdateNodeOrders(items []NodeOrderUpdate, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		for _, item := range items {
			if item.ID <= 0 {
				return ErrNodeNotFound
			}
			result := tx.Model(&model.Node{}).
				Where("id = ?", item.ID).
				Updates(map[string]interface{}{
					"inx":          item.Inx,
					"updated_time": sql.NullInt64{Int64: now, Valid: true},
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrNodeNotFound
			}
		}
		return nil
	})
}

func (r *Repository) UpdateNodeExpiryReminderDismissed(nodeID int64, dismissed int) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.Node{}).
		Where("id = ?", nodeID).
		Update("expiry_reminder_dismissed", dismissed).Error
}

var ErrNodeDeleteBlocked = errors.New("无法删除该服务器")

type NodeDeleteBlockedError struct {
	TunnelNames []string
}

func (e *NodeDeleteBlockedError) Error() string {
	if len(e.TunnelNames) == 0 {
		return "无法删除该服务器：它仍是存在转发规则的隧道的最后一个入口服务器，请先迁移或删除相关转发，或为隧道新增其他入口服务器"
	}
	return fmt.Sprintf("无法删除该服务器：它仍是隧道「%s」的最后一个入口服务器且隧道下存在转发规则，请先迁移或删除相关转发，或为隧道新增其他入口服务器", strings.Join(e.TunnelNames, "、"))
}

func (e *NodeDeleteBlockedError) Unwrap() error {
	return ErrNodeDeleteBlocked
}

func (r *Repository) CheckNodeDeletable(nodeID int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return checkNodeDeletableTx(r.db, nodeID)
}

func checkNodeDeletableTx(tx *gorm.DB, nodeID int64) error {
	if tx == nil {
		return errors.New("database unavailable")
	}
	if nodeID <= 0 {
		return nil
	}
	if receipt, err := (&Repository{db: tx}).OldestKernelSettlement(nodeID); err != nil {
		return err
	} else if receipt != nil {
		return fmt.Errorf("%w，请等待服务器的计量回执结算后重试", ErrNodeDeleteBlocked)
	}
	type blockingTunnel struct {
		ID   int64
		Name string
	}
	var rows []blockingTunnel
	err := tx.Raw(`
		SELECT DISTINCT t.id, t.name
		FROM tunnel t
		WHERE (
			EXISTS (
				SELECT 1 FROM chain_tunnel c
				WHERE c.tunnel_id = t.id AND c.chain_type = '1' AND c.node_id = ?
			)
			AND NOT EXISTS (
				SELECT 1 FROM chain_tunnel c
				WHERE c.tunnel_id = t.id AND c.chain_type = '1' AND c.node_id <> ?
			)
			AND EXISTS (
				SELECT 1 FROM forward f
				WHERE f.tunnel_id = t.id
			)
		)
		OR EXISTS (
			SELECT 1 FROM forward f
			WHERE f.tunnel_id = t.id
			  AND EXISTS (
				  SELECT 1 FROM forward_port fp
				  WHERE fp.forward_id = f.id AND fp.node_id = ?
			  )
			  AND NOT EXISTS (
				  SELECT 1 FROM forward_port fp
				  WHERE fp.forward_id = f.id AND fp.node_id <> ?
			  )
		)
		ORDER BY t.id ASC
	`, nodeID, nodeID, nodeID, nodeID).Scan(&rows).Error
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			name := strings.TrimSpace(row.Name)
			if name == "" {
				name = fmt.Sprintf("隧道#%d", row.ID)
			}
			names = append(names, name)
		}
		return &NodeDeleteBlockedError{TunnelNames: names}
	}
	var orphanCount int64
	err = tx.Raw(`
		SELECT COUNT(1)
		FROM forward f
		WHERE EXISTS (
			SELECT 1 FROM forward_port fp
			WHERE fp.forward_id = f.id AND fp.node_id = ?
		)
		AND NOT EXISTS (
			SELECT 1 FROM forward_port fp
			WHERE fp.forward_id = f.id AND fp.node_id <> ?
		)
	`, nodeID, nodeID).Scan(&orphanCount).Error
	if err != nil {
		return err
	}
	if orphanCount > 0 {
		return &NodeDeleteBlockedError{}
	}
	return nil
}

func (r *Repository) DeleteNodeCascade(nodeID int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := checkNodeDeletableTx(tx, nodeID); err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&model.PendingForwardCleanup{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&model.NftCounterState{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&model.CounterStream{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&model.CounterEpoch{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&model.ForwardPort{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", nodeID).Delete(&model.ChainTunnel{}).Error; err != nil {
			return err
		}
		if err := deleteNodeKernelsTx(tx, nodeID); err != nil {
			return err
		}
		return tx.Where("id = ?", nodeID).Delete(&model.Node{}).Error
	})
}

func (r *Repository) GetNodePortRange(nodeID int64) (string, error) {
	if r == nil || r.db == nil {
		return "", errors.New("repository not initialized")
	}
	var node model.Node
	err := r.db.Select("port").Where("id = ?", nodeID).First(&node).Error
	if err != nil {
		return "", normalizeNotFoundErr(err)
	}
	return node.Port, nil
}

func (r *Repository) TunnelNameExists(name string) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	var cnt int64
	err := r.db.Model(&model.Tunnel{}).Where("name = ?", name).Count(&cnt).Error
	return cnt > 0, err
}

func (r *Repository) BeginTx() *gorm.DB {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Begin()
}

type TunnelOrderUpdate struct {
	ID  int64 `json:"id"`
	Inx int   `json:"inx"`
}

func (r *Repository) UpdateTunnelOrders(items []TunnelOrderUpdate, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		for _, item := range items {
			if item.ID <= 0 {
				return ErrTunnelNotFound
			}
			result := tx.Model(&model.Tunnel{}).
				Where("id = ?", item.ID).
				Updates(map[string]interface{}{
					"inx":          item.Inx,
					"updated_time": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrTunnelNotFound
			}
		}
		return nil
	})
}

func (r *Repository) UpdateTunnelTx(tx *gorm.DB, tunnelID int64, name string, flow int64, trafficRatio float64, status int, inIP, ipPreference string, now int64) error {
	if tx == nil {
		return errors.New("database unavailable")
	}
	return tx.Model(&model.Tunnel{}).
		Where("id = ?", tunnelID).
		Updates(map[string]interface{}{
			"name":          name,
			"type":          1,
			"flow":          flow,
			"traffic_ratio": trafficRatio,
			"status":        status,
			"in_ip":         nullStringFromInterface(inIP),
			"ip_preference": ipPreference,
			"updated_time":  now,
		}).Error
}

func (r *Repository) DeleteChainTunnelsByTunnelTx(tx *gorm.DB, tunnelID int64) error {
	if tx == nil {
		return errors.New("database unavailable")
	}
	return tx.Where("tunnel_id = ?", tunnelID).Delete(&model.ChainTunnel{}).Error
}

func (r *Repository) CreateChainTunnelTx(tx *gorm.DB, tunnelID int64, chainType string, nodeID int64, port sql.NullInt64, strategy string, inx int, protocol string, connectIp string) error {
	if tx == nil {
		return errors.New("database unavailable")
	}
	ct := model.ChainTunnel{
		TunnelID:  tunnelID,
		ChainType: chainType,
		NodeID:    nodeID,
		Port:      port,
		Strategy:  nullStringFromInterface(strategy),
		Inx:       nullInt64FromInterface(inx),
		Protocol:  nullStringFromInterface(protocol),
		ConnectIP: sql.NullString{String: connectIp, Valid: connectIp != ""},
	}
	return tx.Create(&ct).Error
}

func (r *Repository) RollbackTunnelUpdate(oldTunnel *model.Tunnel, oldChains []model.ChainTunnel, oldForwardPorts map[int64][]model.ForwardPortRecord) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	if oldTunnel == nil {
		return nil
	}
	return r.Transaction(func(txRepo *Repository) error {
		tx := txRepo.db
		oldInIP := ""
		if oldTunnel.InIP.Valid {
			oldInIP = oldTunnel.InIP.String
		}
		if err := r.UpdateTunnelTx(
			tx,
			oldTunnel.ID,
			oldTunnel.Name,
			oldTunnel.Flow,
			oldTunnel.TrafficRatio,
			oldTunnel.Status,
			oldInIP,
			oldTunnel.IPPreference,
			oldTunnel.UpdatedTime,
		); err != nil {
			return err
		}
		if err := r.DeleteChainTunnelsByTunnelTx(tx, oldTunnel.ID); err != nil {
			return err
		}
		for _, ch := range oldChains {
			strategy := ""
			if ch.Strategy.Valid {
				strategy = ch.Strategy.String
			}
			inx := 0
			if ch.Inx.Valid {
				inx = int(ch.Inx.Int64)
			}
			protocol := ""
			if ch.Protocol.Valid {
				protocol = ch.Protocol.String
			}
			connectIP := ""
			if ch.ConnectIP.Valid {
				connectIP = ch.ConnectIP.String
			}
			if err := r.CreateChainTunnelTx(tx, ch.TunnelID, ch.ChainType, ch.NodeID, ch.Port, strategy, inx, protocol, connectIP); err != nil {
				return err
			}
		}
		if len(oldForwardPorts) > 0 {
			fids := make([]int64, 0, len(oldForwardPorts))
			for fid := range oldForwardPorts {
				fids = append(fids, fid)
			}
			// Clear current ports for all forwards being rolled back together first so
			// sibling forwards in the same tunnel do not false-conflict with each other,
			// while conflicts against all other forwards are still rejected.
			if err := tx.Where("forward_id IN ?", fids).Delete(&model.ForwardPort{}).Error; err != nil {
				return err
			}
			for fid, fps := range oldForwardPorts {
				entries := make([]struct {
					NodeID int64
					Port   int
					InIP   string
				}, len(fps))
				for i, fp := range fps {
					entries[i] = struct {
						NodeID int64
						Port   int
						InIP   string
					}{NodeID: fp.NodeID, Port: fp.Port, InIP: fp.InIP}
				}
				if err := txRepo.ReplaceForwardPorts(fid, entries); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (r *Repository) DeleteTunnelCascade(tunnelID int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := deleteTunnelForwardsTx(tx, tunnelID, 0); err != nil {
			return err
		}
		if err := tx.Where("tunnel_id = ?", tunnelID).Delete(&model.UserTunnel{}).Error; err != nil {
			return err
		}
		if err := tx.Where("tunnel_id = ?", tunnelID).Delete(&model.ChainTunnel{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", tunnelID).Delete(&model.Tunnel{}).Error
	})
}

func (r *Repository) TunnelEntryNodeIDs(tunnelID int64) ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ids []int64
	err := r.db.Model(&model.ChainTunnel{}).
		Where("tunnel_id = ? AND chain_type = ?", tunnelID, "1").
		Order("inx ASC, id ASC").
		Pluck("node_id", &ids).Error
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// UpdateForward saves a forward's editable fields.
func (r *Repository) UpdateForward(id int64, name string, tunnelID int64, remoteAddr, strategy string, now int64, proxyProtocol int, proxyProtocolReceive int, proxyProtocolSend int) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	_, proxyProtocolSend = NormalizeForwardProxyProtocol(proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
	return r.db.Model(&model.Forward{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"name":                   name,
			"tunnel_id":              tunnelID,
			"remote_addr":            remoteAddr,
			"strategy":               strategy,
			"proxy_protocol":         proxyProtocol,
			"proxy_protocol_receive": proxyProtocolReceive,
			"proxy_protocol_send":    proxyProtocolSend,
			"updated_time":           now,
		}).Error
}

type ForwardOrderUpdate struct {
	ID  int64 `json:"id"`
	Inx int   `json:"inx"`
}

var ErrForwardOrderForbidden = errors.New("无权修改该转发的排序")

// Check every owner and update the batch in one transaction, so a forbidden
// item cannot leave earlier items partially reordered.
func (r *Repository) UpdateForwardOrdersForActor(items []ForwardOrderUpdate, userID int64, role int, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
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
	})
}

func (r *Repository) UpdateForwardTunnel(forwardID, tunnelID int64, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.Forward{}).
		Where("id = ?", forwardID).
		Updates(map[string]interface{}{"tunnel_id": tunnelID, "updated_time": now}).Error
}

func (r *Repository) DeleteForwardCascade(forwardID int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		// A normal, confirmed delete already reset the realm counters. A
		// force-delete or a failed ledger write still needs the old owner.
		unsettled := tx.Table("forward_port AS p").Select("p.forward_id").
			Where("p.forward_id = ?", forwardID).
			Where(`EXISTS (SELECT 1 FROM nft_counter_state c WHERE c.forward_id=p.forward_id
				AND c.node_id=p.node_id AND c.rule_hash LIKE 'realm:%' AND c.rule_hash <> 'realm:removed')
				OR EXISTS (SELECT 1 FROM pending_kernel_settlement s WHERE s.node_id=p.node_id)`)
		if err := queueForwardAccountingTx(tx, unsettled); err != nil {
			return err
		}
		return deleteForwardRowsTx(tx, tx.Where("id = ?", forwardID))
	})
}

func (r *Repository) ReplaceForwardPorts(forwardID int64, entries []struct {
	NodeID int64
	Port   int
	InIP   string
}) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		for _, e := range entries {
			if e.NodeID <= 0 || e.Port <= 0 {
				continue
			}
			occupied, err := hasOtherForwardOnNodePortTx(tx, e.NodeID, e.Port, forwardID)
			if err != nil {
				return err
			}
			if occupied {
				return fmt.Errorf("%w: node=%d port=%d", ErrForwardPortConflict, e.NodeID, e.Port)
			}
		}
		if err := tx.Where("forward_id = ?", forwardID).Delete(&model.ForwardPort{}).Error; err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		rows := make([]model.ForwardPort, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, model.ForwardPort{
				ForwardID: forwardID,
				NodeID:    e.NodeID,
				Port:      e.Port,
				InIP:      sql.NullString{String: e.InIP, Valid: e.InIP != ""},
			})
		}
		return tx.Create(&rows).Error
	})
}

func (r *Repository) RollbackForwardFields(id, userID int64, userName, name string, tunnelID int64, remoteAddr, strategy string, status int, proxyProtocol int, proxyProtocolReceive int, proxyProtocolSend int, now int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	_, proxyProtocolSend = NormalizeForwardProxyProtocol(proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
	return r.db.Model(&model.Forward{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"user_id":                userID,
			"user_name":              userName,
			"name":                   name,
			"tunnel_id":              tunnelID,
			"remote_addr":            remoteAddr,
			"strategy":               strategy,
			"status":                 status,
			"proxy_protocol":         proxyProtocol,
			"proxy_protocol_receive": proxyProtocolReceive,
			"proxy_protocol_send":    proxyProtocolSend,
			"updated_time":           now,
		}).Error
}

func (r *Repository) GetUsedPortsOnNodeAsMap(nodeID int64) (map[int]bool, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	used := make(map[int]bool)
	var forwardPorts []int
	if err := r.db.Model(&model.ForwardPort{}).Where("node_id = ?", nodeID).Pluck("port", &forwardPorts).Error; err != nil {
		return nil, err
	}
	for _, p := range forwardPorts {
		used[p] = true
	}
	return used, nil
}

func (r *Repository) CreateForwardTx(userID int64, userName, name string, tunnelID int64, remoteAddr, strategy string, now int64, inx int, entryNodeIDs []int64, port int, inIp string, proxyProtocol int, proxyProtocolReceive int, proxyProtocolSend int) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("repository not initialized")
	}
	_, proxyProtocolSend = NormalizeForwardProxyProtocol(proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
	var forwardID int64
	err := r.db.Transaction(func(tx *gorm.DB) error {
		fwd := model.Forward{
			UserID:               userID,
			UserName:             userName,
			Name:                 name,
			TunnelID:             tunnelID,
			RemoteAddr:           remoteAddr,
			Strategy:             strategy,
			InFlow:               0,
			OutFlow:              0,
			CreatedTime:          now,
			UpdatedTime:          now,
			Status:               1,
			Inx:                  inx,
			ProxyProtocol:        proxyProtocol,
			ProxyProtocolReceive: proxyProtocolReceive,
			ProxyProtocolSend:    proxyProtocolSend,
		}
		if err := tx.Create(&fwd).Error; err != nil {
			return err
		}
		forwardID = fwd.ID
		for _, nodeID := range entryNodeIDs {
			occupied, err := hasOtherForwardOnNodePortTx(tx, nodeID, port, forwardID)
			if err != nil {
				return err
			}
			if occupied {
				return fmt.Errorf("%w: node=%d port=%d", ErrForwardPortConflict, nodeID, port)
			}
			fp := model.ForwardPort{
				ForwardID: forwardID,
				NodeID:    nodeID,
				Port:      port,
				InIP:      sql.NullString{String: inIp, Valid: inIp != ""},
			}
			if err := tx.Create(&fp).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return forwardID, err
}

func (r *Repository) CreateTunnelTx(tx *gorm.DB, name string, trafficRatio float64, flow int64, now int64, status int, inIP interface{}, inx int, ipPreference string) (int64, error) {
	inIPVal := nullStringFromInterface(inIP)
	tunnel := model.Tunnel{
		Name:         name,
		TrafficRatio: trafficRatio,
		Type:         1,
		Flow:         flow,
		CreatedTime:  now,
		UpdatedTime:  now,
		Status:       status,
		InIP:         inIPVal,
		Inx:          inx,
		IPPreference: ipPreference,
	}
	if err := tx.Create(&tunnel).Error; err != nil {
		return 0, err
	}
	if trafficRatio == 0 {
		if err := tx.Model(&model.Tunnel{}).Where("id = ?", tunnel.ID).Update("traffic_ratio", 0.0).Error; err != nil {
			return 0, err
		}
	}
	return tunnel.ID, nil
}

func normalizeNotFoundErr(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sql.ErrNoRows
	}
	return err
}

func nullStringFromInterface(v interface{}) sql.NullString {
	switch t := v.(type) {
	case nil:
		return sql.NullString{}
	case sql.NullString:
		return t
	case *sql.NullString:
		if t == nil {
			return sql.NullString{}
		}
		return *t
	case string:
		if t == "" {
			return sql.NullString{}
		}
		return sql.NullString{String: t, Valid: true}
	case *string:
		if t == nil || *t == "" {
			return sql.NullString{}
		}
		return sql.NullString{String: *t, Valid: true}
	default:
		return sql.NullString{}
	}
}

func nullInt64FromInterface(v interface{}) sql.NullInt64 {
	switch t := v.(type) {
	case nil:
		return sql.NullInt64{}
	case sql.NullInt64:
		return t
	case *sql.NullInt64:
		if t == nil {
			return sql.NullInt64{}
		}
		return *t
	case int64:
		return sql.NullInt64{Int64: t, Valid: true}
	case *int64:
		if t == nil {
			return sql.NullInt64{}
		}
		return sql.NullInt64{Int64: *t, Valid: true}
	case int:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case int32:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case int16:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case int8:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case uint64:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case uint:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case uint32:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case uint16:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case uint8:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	case float64:
		return sql.NullInt64{Int64: int64(t), Valid: true}
	default:
		return sql.NullInt64{}
	}
}

func stringFromInterface(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case sql.NullString:
		if t.Valid {
			return t.String
		}
		return ""
	case *sql.NullString:
		if t != nil && t.Valid {
			return t.String
		}
		return ""
	case []byte:
		return string(t)
	default:
		return ""
	}
}

func (r *Repository) AdvanceNodeRenewalCycles(now int64) (int, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}

	var nodes []model.Node
	if err := r.db.Where("renewal_cycle IS NOT NULL AND renewal_cycle != '' AND expiry_time IS NOT NULL").Find(&nodes).Error; err != nil {
		return 0, fmt.Errorf("list nodes with renewal cycle: %w", err)
	}

	advanced := 0
	for _, node := range nodes {
		if !node.ExpiryTime.Valid || node.ExpiryTime.Int64 <= 0 {
			continue
		}

		cycleMonths := model.RenewalCycleMonths(node.RenewalCycle.String)
		if cycleMonths == 0 {
			continue
		}

		anchorTime := node.ExpiryTime.Int64
		for anchorTime <= now {
			nextAnchor := advanceByMonths(anchorTime, cycleMonths)
			if nextAnchor <= anchorTime {
				break
			}
			anchorTime = nextAnchor
		}

		if anchorTime == node.ExpiryTime.Int64 {
			continue
		}

		if err := r.db.Model(&model.Node{}).Where("id = ?", node.ID).Update("expiry_time", anchorTime).Error; err != nil {
			continue
		}
		advanced++
	}

	return advanced, nil
}

func advanceByMonths(timestamp int64, months int) int64 {
	t := time.Unix(timestamp/1000, 0)
	next := t.AddDate(0, months, 0)
	return next.UnixMilli()
}

func (r *Repository) NextIndex(table string) int {
	if r == nil || r.db == nil {
		return 0
	}
	var modelRef interface{}
	switch table {
	case "node":
		modelRef = &model.Node{}
	case "tunnel":
		modelRef = &model.Tunnel{}
	case "forward":
		modelRef = &model.Forward{}
	default:
		return 0
	}

	type inxRow struct {
		Inx int
	}
	var row inxRow
	err := r.db.Model(modelRef).
		Select("inx").
		Order("inx ASC, id ASC").
		Limit(1).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0
	}
	if err != nil {
		return 0
	}
	return row.Inx - 1
}

func (r *Repository) ListTunnelChainNodeIDsTx(tx *gorm.DB, tunnelID int64) ([]int64, error) {
	var ids []int64
	err := tx.Model(&model.ChainTunnel{}).Where("tunnel_id = ?", tunnelID).Pluck("node_id", &ids).Error
	return ids, err
}

// SetManualForwardStatus pauses or resumes a forward by hand.
func (r *Repository) SetManualForwardStatus(_ int64, forwardID int64, status int, now int64) error {
	reason := model.ForwardPauseReasonNone
	if status == 0 {
		reason = model.ForwardPauseReasonManual
	}
	return r.UpdateForwardStatusWithReason(forwardID, status, reason, now)
}
