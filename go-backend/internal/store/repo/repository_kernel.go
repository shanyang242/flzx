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

func deleteNodeKernelsTx(tx *gorm.DB, nodeID int64) error {
	return tx.Where("node_id = ?", nodeID).Delete(&model.NodeKernel{}).Error
}

// ListRealmForwardsByNode lists all forwards (paused ones included) that have
// an entry port on nodeID.
func (r *Repository) ListRealmForwardsByNode(nodeID int64) ([]model.ForwardRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var forwards []model.Forward
	err := r.db.Model(&model.Forward{}).
		Joins("JOIN forward_port ON forward_port.forward_id = forward.id").
		Where("forward_port.node_id = ?", nodeID).
		Order("forward.id ASC").
		Distinct("forward.*").
		Find(&forwards).Error
	if err != nil {
		return nil, err
	}
	return forwardRecordsFromModels(forwards), nil
}

// ListRealmGrantsByNode loads only account/tunnel pairs used on this node.
func (r *Repository) ListRealmGrantsByNode(nodeID int64) ([]model.UserTunnel, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}
	var grants []model.UserTunnel
	err := r.db.Model(&model.UserTunnel{}).
		Joins("JOIN forward AS f ON f.user_id = user_tunnel.user_id AND f.tunnel_id = user_tunnel.tunnel_id").
		Joins("JOIN forward_port AS fp ON fp.forward_id = f.id").
		Where("fp.node_id = ?", nodeID).Distinct("user_tunnel.*").Find(&grants).Error
	return grants, err
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func NormalizeForwardProxyProtocol(legacy, receive, send int) (int, int) {
	if receive < 0 || receive > 2 {
		receive = 0
	}
	if send == 0 && legacy > 0 {
		send = legacy
	}
	if send < 0 || send > 2 {
		send = 0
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
