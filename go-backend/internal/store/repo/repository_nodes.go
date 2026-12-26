package repo

import (
	"errors"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

// ─── Node Queries ────────────────────────────────────────────────────

func (r *Repository) GetNodeBySecret(secret string) (*model.Node, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var n model.Node
	err := r.db.Where("secret = ?", secret).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (r *Repository) GetNodeByID(id int64) (*model.Node, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var n model.Node
	err := r.db.Where("id = ?", id).First(&n).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (r *Repository) UpdateNodeOnline(nodeID int64, status int, version string) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Model(&model.Node{}).Where("id = ?", nodeID).Updates(map[string]interface{}{
		"status": status, "version": version, "updated_time": unixMilliNow(),
	}).Error
}

func (r *Repository) UpdateNodeStatus(nodeID int64, status int) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Model(&model.Node{}).Where("id = ?", nodeID).Updates(map[string]interface{}{
		"status": status, "updated_time": unixMilliNow(),
	}).Error
}

// ─── List Methods (return map[string]interface{}) ────────────────────

// ListNodeVersions avoids loading credentials and unrelated node configuration
// on every update-progress refresh.
func (r *Repository) ListNodeVersions() ([]model.Node, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var nodes []model.Node
	err := r.db.Select("id", "version").Order("inx ASC, id ASC").Find(&nodes).Error
	return nodes, err
}

func (r *Repository) ListNodes() ([]map[string]interface{}, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var nodes []model.Node
	if err := r.db.Order("inx ASC, id ASC").Find(&nodes).Error; err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(nodes))
	for _, n := range nodes {
		items = append(items, map[string]interface{}{
			"id": n.ID, "inx": n.Inx, "name": n.Name,
			"remark":       nullableString(n.Remark),
			"expiryTime":   nullableInt64(n.ExpiryTime),
			"renewalCycle": nullableString(n.RenewalCycle),
			"ip":           n.ServerIP, "serverIp": n.ServerIP,
			"serverIpV4":              nullableString(n.ServerIPV4),
			"serverIpV6":              nullableString(n.ServerIPV6),
			"extraIPs":                nullableString(n.ExtraIPs),
			"port":                    n.Port,
			"tcpListenAddr":           n.TCPListenAddr,
			"udpListenAddr":           n.UDPListenAddr,
			"blockHttp":               n.BlockHTTP,
			"blockTls":                n.BlockTLS,
			"blockSocks":              n.BlockSOCKS,
			"version":                 nullableString(n.Version),
			"status":                  n.Status,
			"expiryReminderDismissed": n.ExpiryReminderDismissed,
			"interfaceName":           nullableString(n.InterfaceName),
			"nftError":                n.NftError,
			"hostOs":                  n.HostOS,
			"hostKernel":              n.HostKernel,
			"hostArch":                n.HostArch,
			"hostCpuName":             n.HostCPUName,
			"hostVirtualization":      n.HostVirtualization,
		})
	}
	return items, nil
}
