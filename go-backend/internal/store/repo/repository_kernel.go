package repo

import (
	"errors"
	"strings"

	"go-backend/internal/store/model"

	"gorm.io/gorm"
)

func (r *Repository) ListNodeKernels(nodeID int64) ([]model.NodeKernel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var rows []model.NodeKernel
	q := r.db.Order("node_id ASC, id ASC")
	if nodeID > 0 {
		q = q.Where("node_id = ?", nodeID)
	}
	return rows, q.Find(&rows).Error
}

func (r *Repository) ListKernelNodeIDs() ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var kernelIDs []int64
	if err := r.db.Model(&model.NodeKernel{}).Distinct("node_id").Order("node_id ASC").Pluck("node_id", &kernelIDs).Error; err != nil {
		return nil, err
	}
	return kernelIDs, nil
}

// ListRealmNodeIDs returns distinct node IDs that have at least one forward
// port belonging to a realm-engine tunnel.
func (r *Repository) ListRealmNodeIDs() ([]int64, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ids []int64
	err := r.db.Table("forward_port").
		Joins("JOIN forward ON forward.id = forward_port.forward_id").
		Joins("JOIN tunnel ON tunnel.id = forward.tunnel_id").
		Where("tunnel.engine = ?", "realm").
		Distinct().
		Order("forward_port.node_id ASC").
		Pluck("forward_port.node_id", &ids).Error
	return ids, err
}

func (r *Repository) GetNodeKernel(id int64) (*model.NodeKernel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var k model.NodeKernel
	err := r.db.Where("id = ?", id).First(&k).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &k, err
}

func (r *Repository) GetNodeKernelByType(nodeID int64, kernelType string) (*model.NodeKernel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var k model.NodeKernel
	err := r.db.Where("node_id = ? AND kernel_type = ?", nodeID, kernelType).First(&k).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &k, err
}

func (r *Repository) CreateNodeKernel(k *model.NodeKernel) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Create(k).Error
}

// UpdateNodeKernelFields updates selected columns; zero values are written.
func (r *Repository) UpdateNodeKernelFields(id int64, fields map[string]interface{}) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.NodeKernel{}).Where("id = ?", id).Updates(fields).Error
}

func (r *Repository) DeleteNodeKernel(id int64) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Where("id = ?", id).Delete(&model.NodeKernel{}).Error
}

func deleteNodeKernelsTx(tx *gorm.DB, nodeID int64) error {
	return tx.Where("node_id = ?", nodeID).Delete(&model.NodeKernel{}).Error
}

// ListRealmForwardsByNode lists the forwards, paused ones included, with a
// port on the node in tunnels run by realm.
func (r *Repository) ListRealmForwardsByNode(nodeID int64) ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var forwards []model.Forward
	err := r.db.Model(&model.Forward{}).
		Joins("JOIN forward_port ON forward_port.forward_id = forward.id").
		Joins("JOIN tunnel ON tunnel.id = forward.tunnel_id").
		Where("forward_port.node_id = ? AND tunnel.engine = ?", nodeID, "realm").
		Order("forward.id ASC").
		Distinct("forward.*").
		Find(&forwards).Error
	if err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(forwards), nil
}

// ListRealmForwardPortsByUser includes paused forwards so deleting a user can
// remove every realm endpoint from its nodes before discarding the bindings.
func (r *Repository) ListRealmForwardPortsByUser(userID int64) ([]model.ForwardPort, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var ports []model.ForwardPort
	err := r.db.Model(&model.ForwardPort{}).Select("forward_port.*").
		Joins("JOIN forward ON forward.id = forward_port.forward_id").
		Joins("JOIN tunnel ON tunnel.id = forward.tunnel_id").
		Where("forward.user_id = ? AND tunnel.engine = ?", userID, "realm").
		Order("forward_port.id ASC").Find(&ports).Error
	return ports, err
}

func forwardRecordsFromModels(forwards []model.Forward) []model.ForwardRecord {
	rows := make([]model.ForwardRecord, 0, len(forwards))
	for _, f := range forwards {
		proxyProtocolReceive, proxyProtocolSend := normalizeForwardProxyProtocol(f.ProxyProtocol, f.ProxyProtocolReceive, f.ProxyProtocolSend)
		rows = append(rows, model.ForwardRecord{
			ID:                   f.ID,
			UserID:               f.UserID,
			UserName:             f.UserName,
			Name:                 f.Name,
			TunnelID:             f.TunnelID,
			RemoteAddr:           f.RemoteAddr,
			Strategy:             f.Strategy,
			Status:               f.Status,
			SpeedID:              f.SpeedID,
			MaxConn:              f.MaxConn,
			IPMaxConn:            f.IPMaxConn,
			IPSpeedID:            f.IPSpeedID,
			ProxyProtocol:        f.ProxyProtocol,
			ProxyProtocolReceive: proxyProtocolReceive,
			ProxyProtocolSend:    proxyProtocolSend,
		})
	}
	for i := range rows {
		if strings.TrimSpace(rows[i].Strategy) == "" {
			rows[i].Strategy = "fifo"
		}
	}
	return rows
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func normalizeForwardProxyProtocol(legacy, receive, send int) (int, int) {
	if send == 0 && legacy > 0 {
		send = legacy
	}
	return receive, send
}

// NodeHostFacts is what an agent reports about its machine.
type NodeHostFacts struct {
	OS, Kernel, Arch, CPUName, Virtualization string
}

// SetNodeHostFacts stores what the node's agent reports about its machine,
// writing only when something changed.
func (r *Repository) SetNodeHostFacts(nodeID int64, f NodeHostFacts) error {
	if r == nil || r.db == nil {
		return errors.New("repository not initialized")
	}
	return r.db.Model(&model.Node{}).
		Where("id = ? AND (host_os <> ? OR host_kernel <> ? OR host_arch <> ? OR host_cpu_name <> ? OR host_virtualization <> ?)",
			nodeID, f.OS, f.Kernel, f.Arch, f.CPUName, f.Virtualization).
		Updates(map[string]interface{}{
			"host_os": f.OS, "host_kernel": f.Kernel, "host_arch": f.Arch,
			"host_cpu_name": f.CPUName, "host_virtualization": f.Virtualization,
		}).Error
}

// SetNodeNftError records why a node's agent cannot count per-port traffic.
func (r *Repository) SetNodeNftError(nodeID int64, msg string) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("repository not initialized")
	}
	res := r.db.Model(&model.Node{}).Where("id = ? AND nft_error <> ?", nodeID, msg).
		Update("nft_error", msg)
	return res.RowsAffected > 0, res.Error
}
