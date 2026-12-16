package repo

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

func (r *Repository) UserTunnelExistsByUserAndTunnel(userID, tunnelID int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	var count int64
	err := r.db.Model(&model.UserTunnel{}).
		Where("user_id = ? AND tunnel_id = ? AND status = 1", userID, tunnelID).
		Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *Repository) ListForwardsByTunnel(tunnelID int64) ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	return r.ListForwardsByTunnelTx(r.db, tunnelID)
}

func (r *Repository) ListForwardsByTunnelTx(tx *gorm.DB, tunnelID int64) ([]model.ForwardRecord, error) {
	if tx == nil {
		return nil, errors.New("database unavailable")
	}
	var forwards []model.Forward
	err := tx.Where("tunnel_id = ?", tunnelID).Order("id ASC").Find(&forwards).Error
	if err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(forwards), nil
}

func (r *Repository) ListForwardPorts(forwardID int64) ([]model.ForwardPortRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	return r.ListForwardPortsTx(r.db, forwardID)
}

func (r *Repository) ListForwardPortsTx(tx *gorm.DB, forwardID int64) ([]model.ForwardPortRecord, error) {
	if tx == nil {
		return nil, errors.New("database unavailable")
	}
	var ports []model.ForwardPort
	err := tx.Where("forward_id = ?", forwardID).Order("id ASC").Find(&ports).Error
	if err != nil {
		return nil, err
	}
	rows := make([]model.ForwardPortRecord, 0, len(ports))
	for _, p := range ports {
		inIP := ""
		if p.InIP.Valid {
			inIP = p.InIP.String
		}
		rows = append(rows, model.ForwardPortRecord{NodeID: p.NodeID, Port: p.Port, InIP: inIP})
	}
	return rows, nil
}

func (r *Repository) ListForwardPortsByForwardIDs(forwardIDs []int64) (map[int64][]model.ForwardPortRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	out := make(map[int64][]model.ForwardPortRecord, len(forwardIDs))
	if len(forwardIDs) == 0 {
		return out, nil
	}
	var ports []model.ForwardPort
	if err := r.db.Where("forward_id IN ?", forwardIDs).Order("id ASC").Find(&ports).Error; err != nil {
		return nil, err
	}
	for _, p := range ports {
		inIP := ""
		if p.InIP.Valid {
			inIP = p.InIP.String
		}
		out[p.ForwardID] = append(out[p.ForwardID], model.ForwardPortRecord{NodeID: p.NodeID, Port: p.Port, InIP: inIP})
	}
	return out, nil
}

func (r *Repository) GetTunnelsByIDs(ids []int64) (map[int64]*model.TunnelRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	out := make(map[int64]*model.TunnelRecord, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []model.Tunnel
	if err := r.db.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		t := rows[i]
		out[t.ID] = &model.TunnelRecord{
			ID:           t.ID,
			Type:         t.Type,
			Status:       t.Status,
			Flow:         t.Flow,
			TrafficRatio: t.TrafficRatio,
		}
	}
	return out, nil
}

func (r *Repository) GetUsersByIDs(ids []int64) (map[int64]*model.User, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	out := make(map[int64]*model.User, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []model.User
	if err := r.db.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		u := rows[i]
		out[u.ID] = &u
	}
	return out, nil
}

func (r *Repository) GetTunnelModel(id int64) (*model.Tunnel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var t model.Tunnel
	err := r.db.Where("id = ?", id).First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (r *Repository) ListChainTunnelsByTunnel(tunnelID int64) ([]model.ChainTunnel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []model.ChainTunnel
	if err := r.db.Where("tunnel_id = ?", tunnelID).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func hasOtherForwardOnNodePortTx(tx *gorm.DB, nodeID int64, port int, currentForwardID int64) (bool, error) {
	if tx == nil {
		return false, errors.New("database unavailable")
	}
	if nodeID <= 0 || port <= 0 {
		return false, nil
	}
	var count int64
	err := tx.Model(&model.ForwardPort{}).
		Where("node_id = ? AND port = ? AND forward_id <> ?", nodeID, port, currentForwardID).
		Limit(1).
		Count(&count).Error
	return count > 0, err
}

func (r *Repository) HasOtherForwardOnNodePort(nodeID int64, port int, currentForwardID int64) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	return hasOtherForwardOnNodePortTx(r.db, nodeID, port, currentForwardID)
}

func (r *Repository) GetNodeRecord(nodeID int64) (*model.NodeRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var n model.Node
	err := r.db.Where("id = ?", nodeID).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return nodeRecordFromModel(&n), nil
}

func (r *Repository) GetNodeRecordTx(tx *gorm.DB, nodeID int64) (*model.NodeRecord, error) {
	if tx == nil {
		return nil, errors.New("database unavailable")
	}
	var n model.Node
	err := tx.Where("id = ?", nodeID).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return nodeRecordFromModel(&n), nil
}

func nodeRecordFromModel(n *model.Node) *model.NodeRecord {
	if n == nil {
		return nil
	}
	rec := &model.NodeRecord{
		ID:            n.ID,
		Name:          n.Name,
		ServerIP:      n.ServerIP,
		Status:        n.Status,
		PortRange:     n.Port,
		TCPListenAddr: n.TCPListenAddr,
		UDPListenAddr: n.UDPListenAddr,
	}
	if n.ServerIPV4.Valid {
		rec.ServerIPv4 = strings.TrimSpace(n.ServerIPV4.String)
	}
	if n.ServerIPV6.Valid {
		rec.ServerIPv6 = strings.TrimSpace(n.ServerIPV6.String)
	}
	if n.ExtraIPs.Valid {
		rec.ExtraIPs = strings.TrimSpace(n.ExtraIPs.String)
	}
	if n.InterfaceName.Valid {
		rec.InterfaceName = strings.TrimSpace(n.InterfaceName.String)
	}
	if rec.TCPListenAddr == "" {
		rec.TCPListenAddr = "[::]"
	}
	if rec.UDPListenAddr == "" {
		rec.UDPListenAddr = "[::]"
	}
	if strings.TrimSpace(rec.Name) == "" {
		rec.Name = fmt.Sprintf("node_%d", rec.ID)
	}
	return rec
}

func (r *Repository) GetTunnelName(tunnelID int64) (string, error) {
	if r == nil || r.db == nil {
		return "", errors.New("repository not initialized")
	}
	var name string
	err := r.db.Model(&model.Tunnel{}).Where("id = ?", tunnelID).Pluck("name", &name).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", nil
		}
		return "", err
	}
	return name, nil
}

func (r *Repository) ListChainNodesForTunnel(tunnelID int64) ([]model.ChainNodeRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	type row struct {
		ChainType string
		Inx       sql.NullInt64
		NodeID    int64
		Port      sql.NullInt64
		Name      sql.NullString
		Protocol  sql.NullString
		Strategy  sql.NullString
		ConnectIP sql.NullString
	}
	var rows []row
	err := r.db.Model(&model.ChainTunnel{}).
		Select("chain_tunnel.chain_type, chain_tunnel.inx, chain_tunnel.node_id, chain_tunnel.port, node.name, chain_tunnel.protocol, chain_tunnel.strategy, chain_tunnel.connect_ip").
		Joins("LEFT JOIN node ON node.id = chain_tunnel.node_id").
		Where("chain_tunnel.tunnel_id = ?", tunnelID).
		Order("chain_tunnel.chain_type ASC, chain_tunnel.inx ASC, chain_tunnel.id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make([]model.ChainNodeRecord, 0, len(rows))
	for _, row := range rows {
		chainType := 0
		if v := strings.TrimSpace(row.ChainType); v != "" {
			if parsed, parseErr := strconv.Atoi(v); parseErr == nil {
				chainType = parsed
			}
		}
		inx := int64(0)
		if row.Inx.Valid {
			inx = row.Inx.Int64
		}
		port := 0
		if row.Port.Valid {
			port = int(row.Port.Int64)
		}
		item := model.ChainNodeRecord{
			ChainType: chainType,
			Inx:       inx,
			NodeID:    row.NodeID,
			Port:      port,
		}
		if strings.TrimSpace(row.Name.String) == "" {
			item.NodeName = fmt.Sprintf("node_%d", row.NodeID)
		} else {
			item.NodeName = row.Name.String
		}
		if strings.TrimSpace(row.Protocol.String) == "" {
			item.Protocol = "tls"
		} else {
			item.Protocol = row.Protocol.String
		}
		if strings.TrimSpace(row.Strategy.String) == "" {
			item.Strategy = "round"
		} else {
			item.Strategy = row.Strategy.String
		}
		if row.ConnectIP.Valid {
			item.ConnectIP = row.ConnectIP.String
		}
		result = append(result, item)
	}
	return result, nil
}
