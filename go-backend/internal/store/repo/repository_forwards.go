package repo

import (
	"database/sql"
	"errors"
	"net"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

// ListForwards scopes the query before loading ingress data. Zero selects the admin view.
func (r *Repository) ListForwards(userID int64) ([]map[string]interface{}, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("repository not initialized")
	}

	type fwdRow struct {
		ID                   int64
		UserID               int64
		UserName             string
		Name                 string
		TunnelID             int64
		TunnelName           string
		TrafficRatio         float64
		IPPreference         string
		RemoteAddr           string
		Strategy             string
		InFlow               int64
		OutFlow              int64
		CreatedTime          int64
		UpdatedTime          int64
		Status               int
		Inx                  int
		SpeedID              sql.NullInt64
		MaxConn              int
		IPMaxConn            int
		IPSpeedID            sql.NullInt64
		IPSpeedLimitName     string
		ProxyProtocol        int
		ProxyProtocolReceive int
		ProxyProtocolSend    int
	}

	var rows []fwdRow
	query := r.db.Model(&model.Forward{})
	if userID != 0 {
		query = query.Where("forward.user_id = ?", userID)
	}
	err := query.
		Select("forward.id, forward.user_id, forward.user_name, forward.name, forward.tunnel_id, COALESCE(tunnel.name, '') AS tunnel_name, COALESCE(tunnel.ip_preference, '') AS ip_preference, COALESCE(tunnel.traffic_ratio, 1.0) AS traffic_ratio, forward.remote_addr, COALESCE(forward.strategy, 'fifo') AS strategy, forward.in_flow, forward.out_flow, forward.created_time, forward.updated_time, forward.status, forward.inx, forward.speed_id, forward.max_conn, forward.ip_max_conn, forward.ip_speed_id, COALESCE(ip_speed_limit.name, '') AS ip_speed_limit_name, forward.proxy_protocol, forward.proxy_protocol_receive, forward.proxy_protocol_send").
		Joins("LEFT JOIN tunnel ON tunnel.id = forward.tunnel_id").
		Joins("LEFT JOIN speed_limit AS ip_speed_limit ON ip_speed_limit.id = forward.ip_speed_id").
		Order("forward.inx ASC, forward.id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}

	ids := make([]int64, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
	}
	ingress, err := loadForwardIngress(r.db, ids)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(rows))
	for _, row := range rows {
		proxyProtocolReceive, proxyProtocolSend := normalizeForwardProxyProtocol(row.ProxyProtocol, row.ProxyProtocolReceive, row.ProxyProtocolSend)
		inIP, inPort := resolveForwardIngress(ingress[row.ID], strings.TrimSpace(row.IPPreference))
		item := map[string]interface{}{
			"id": row.ID, "userId": row.UserID, "userName": row.UserName,
			"name": row.Name, "tunnelId": row.TunnelID, "tunnelName": row.TunnelName,
			"tunnelTrafficRatio": row.TrafficRatio,
			"inIp":               nullableForwardIngress(inIP), "inPort": nullableInt64(inPort),
			"remoteAddr": row.RemoteAddr, "strategy": row.Strategy,
			"inFlow": row.InFlow, "outFlow": row.OutFlow,
			"createdTime": row.CreatedTime, "updatedTime": row.UpdatedTime, "status": row.Status, "inx": int64(row.Inx),
			"maxConn":              row.MaxConn,
			"ipMaxConn":            row.IPMaxConn,
			"proxyProtocol":        row.ProxyProtocol,
			"proxyProtocolReceive": proxyProtocolReceive,
			"proxyProtocolSend":    proxyProtocolSend,
		}
		// inIp is the advertised address list, not the configured bind address.
		item["listenIp"] = ""
		if ports := ingress[row.ID]; len(ports) == 1 {
			item["listenIp"] = strings.TrimSpace(ports[0].InIP.String)
		}
		if row.SpeedID.Valid {
			item["speedId"] = row.SpeedID.Int64
		}
		if row.IPSpeedID.Valid {
			item["ipSpeedId"] = row.IPSpeedID.Int64
		}
		if strings.TrimSpace(row.IPSpeedLimitName) != "" {
			item["ipSpeedLimitName"] = row.IPSpeedLimitName
		}
		items = append(items, item)
	}
	return items, nil
}

// ─── Helper Functions ────────────────────────────────────────────────

type forwardIngressRow struct {
	ForwardID                              int64
	Port                                   sql.NullInt64
	ServerIP, ServerIPV4, ServerIPV6, InIP sql.NullString
}

func loadForwardIngress(db *gorm.DB, ids []int64) (map[int64][]forwardIngressRow, error) {
	grouped := make(map[int64][]forwardIngressRow, len(ids))
	for len(ids) > 0 {
		n := min(len(ids), 500)
		var rows []forwardIngressRow
		err := db.Model(&model.ForwardPort{}).
			Select("forward_port.forward_id, forward_port.port, node.server_ip, node.server_ip_v4, node.server_ip_v6, forward_port.in_ip").
			Joins("LEFT JOIN node ON node.id = forward_port.node_id").
			Where("forward_port.forward_id IN ?", ids[:n]).
			Order("forward_port.id ASC").Find(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			grouped[row.ForwardID] = append(grouped[row.ForwardID], row)
		}
		ids = ids[n:]
	}
	return grouped, nil
}

func resolveForwardIngress(fpRows []forwardIngressRow, ipPref string) (string, sql.NullInt64) {
	var inPort sql.NullInt64
	entries := make([]string, 0, len(fpRows))
	seenPairs := make(map[string]struct{})

	firstNonEmpty := func(vals ...string) string {
		for _, v := range vals {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
		return ""
	}

	for _, row := range fpRows {
		if !row.Port.Valid {
			continue
		}
		if !inPort.Valid {
			inPort = row.Port
		}
		var ip string
		if row.InIP.Valid && strings.TrimSpace(row.InIP.String) != "" {
			ip = strings.TrimSpace(row.InIP.String)
		} else {
			switch ipPref {
			case "v6":
				ip = firstNonEmpty(row.ServerIPV6.String, row.ServerIP.String, row.ServerIPV4.String)
			case "v4":
				ip = firstNonEmpty(row.ServerIPV4.String, row.ServerIP.String, row.ServerIPV6.String)
			default:
				ip = firstNonEmpty(row.ServerIP.String, row.ServerIPV4.String, row.ServerIPV6.String)
			}
		}

		if ip != "" {
			pair := formatForwardIngressAddress(ip, row.Port.Int64)
			if _, ok := seenPairs[pair]; !ok {
				seenPairs[pair] = struct{}{}
				entries = append(entries, pair)
			}
		}
	}

	return strings.Join(entries, ","), inPort
}

func formatForwardIngressAddress(host string, port int64) string {
	host = strings.TrimSpace(host)
	if host == "" || port <= 0 {
		return ""
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	}
	return net.JoinHostPort(host, strconv.FormatInt(port, 10))
}

func nullableForwardIngress(v string) interface{} {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return v
}
