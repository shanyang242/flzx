package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/http/response"
)

const maxSpeedLimitMbps = 1000000

type speedLimitView struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Speed       int    `json:"speed"`
	Status      int    `json:"status"`
	UsageCount  int64  `json:"usageCount"`
	CreatedTime int64  `json:"createdTime"`
	UpdatedTime int64  `json:"updatedTime"`
}

type speedLimitMutationRequest struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Speed  int    `json:"speed"`
	Status *int   `json:"status"`
}

// formatGostLimiterSpeed converts Mbps (megabits per second) to the MB/s string
// expected by go-gost's traffic limiter (e.g. 100 Mbps -> "12.5MB", 1 Mbps -> "0.125MB").
func formatGostLimiterSpeed(speedMbps int) string {
	if speedMbps < 1 {
		speedMbps = 1
	}
	mbs := float64(speedMbps) / 8.0
	return strconv.FormatFloat(mbs, 'f', -1, 64) + "MB"
}

func buildGostLimiterPayload(limiterID int64, speedMbps int) map[string]interface{} {
	rate := formatGostLimiterSpeed(speedMbps)
	return map[string]interface{}{
		"name":   strconv.FormatInt(limiterID, 10),
		"limits": []string{fmt.Sprintf("$ %s %s", rate, rate)},
	}
}

func (h *Handler) ensureNodeSpeedLimiter(nodeID, limiterID int64, speedMbps int) error {
	if h == nil || h.wsServer == nil || nodeID <= 0 || limiterID <= 0 || speedMbps <= 0 {
		return nil
	}
	data := buildGostLimiterPayload(limiterID, speedMbps)
	updatePayload := map[string]interface{}{
		"limiter": strconv.FormatInt(limiterID, 10),
		"data":    data,
	}
	_, err := h.sendNodeCommand(nodeID, "UpdateLimiters", updatePayload, true, false)
	if err != nil && isNotFoundError(err) {
		_, err = h.sendNodeCommand(nodeID, "AddLimiters", data, true, false)
	}
	return err
}

func (h *Handler) deleteNodeSpeedLimiter(nodeID, limiterID int64) error {
	if h == nil || h.wsServer == nil || nodeID <= 0 || limiterID <= 0 {
		return nil
	}
	payload := map[string]interface{}{
		"limiter": strconv.FormatInt(limiterID, 10),
	}
	_, err := h.sendNodeCommand(nodeID, "DeleteLimiters", payload, false, true)
	return err
}

// resolveForwardEffectiveLimiter resolves the (userTunnelID, limiterID, speedMbps)
// that should apply to a forward. A forward-level speed_id overrides user_tunnel.speed_id.
func (h *Handler) resolveForwardEffectiveLimiter(forward *forwardRecord) (int64, *int64, *int, error) {
	if h == nil || forward == nil {
		return 0, nil, nil, nil
	}
	userTunnelID, limiterID, speedMbps, err := h.resolveUserTunnelAndLimiter(forward.UserID, forward.TunnelID)
	if err != nil {
		return 0, nil, nil, err
	}
	if forward.SpeedID.Valid && forward.SpeedID.Int64 > 0 {
		sl, slErr := h.repo.GetSpeedLimitByID(forward.SpeedID.Int64)
		if slErr != nil {
			return userTunnelID, nil, nil, slErr
		}
		if sl != nil && sl.Status == 1 && sl.Speed > 0 {
			id := sl.ID
			spd := sl.Speed
			limiterID = &id
			speedMbps = &spd
		}
	}
	return userTunnelID, limiterID, speedMbps, nil
}

func (h *Handler) speedLimitList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	rows, err := h.repo.ListSpeedLimits()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	usageMap, err := h.repo.CountSpeedLimitUsageMap()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	items := make([]speedLimitView, 0, len(rows))
	for _, row := range rows {
		updated := row.CreatedTime
		if row.UpdatedTime.Valid && row.UpdatedTime.Int64 > 0 {
			updated = row.UpdatedTime.Int64
		}
		items = append(items, speedLimitView{
			ID:          row.ID,
			Name:        row.Name,
			Speed:       row.Speed,
			Status:      row.Status,
			UsageCount:  usageMap[row.ID],
			CreatedTime: row.CreatedTime,
			UpdatedTime: updated,
		})
	}
	response.WriteJSON(w, response.OK(items))
}

func (h *Handler) speedLimitTunnels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	items, err := h.repo.ListEnabledTunnelSummaries()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(items))
}

func (h *Handler) speedLimitCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req speedLimitMutationRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 100 {
		response.WriteJSON(w, response.ErrDefault("限速规则名称不能为空且不超过 100 个字符"))
		return
	}
	if req.Speed < 1 || req.Speed > maxSpeedLimitMbps {
		response.WriteJSON(w, response.ErrDefault("限速值必须在 1–1000000 Mbps 之间"))
		return
	}
	dup, err := h.repo.SpeedLimitNameExists(name, 0)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if dup {
		response.WriteJSON(w, response.ErrDefault("限速规则名称已存在"))
		return
	}
	status := 1
	if req.Status != nil && *req.Status == 0 {
		status = 0
	}
	now := time.Now().UnixMilli()
	id, err := h.repo.CreateSpeedLimit(name, req.Speed, status, now)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(map[string]interface{}{"id": id}))
}

func (h *Handler) speedLimitUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req speedLimitMutationRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("限速规则 ID 不能为空"))
		return
	}
	existing, err := h.repo.GetSpeedLimitByID(req.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("限速规则不存在"))
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 100 {
		response.WriteJSON(w, response.ErrDefault("限速规则名称不能为空且不超过 100 个字符"))
		return
	}
	if req.Speed < 1 || req.Speed > maxSpeedLimitMbps {
		response.WriteJSON(w, response.ErrDefault("限速值必须在 1–1000000 Mbps 之间"))
		return
	}
	dup, err := h.repo.SpeedLimitNameExists(name, existing.ID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if dup {
		response.WriteJSON(w, response.ErrDefault("限速规则名称已存在"))
		return
	}
	status := existing.Status
	if req.Status != nil {
		if *req.Status == 0 {
			status = 0
		} else {
			status = 1
		}
	}
	now := time.Now().UnixMilli()
	if err := h.repo.UpdateSpeedLimit(existing.ID, name, req.Speed, status, now); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	warnings := h.syncUpdatedSpeedLimit(existing.ID, req.Speed, existing.Status != status, status)
	if len(warnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": warnings}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) syncUpdatedSpeedLimit(speedID int64, speedMbps int, statusChanged bool, newStatus int) []string {
	if h == nil || h.repo == nil || h.wsServer == nil {
		return nil
	}
	warnings := make([]string, 0)
	if statusChanged {
		forwards, err := h.repo.ListForwardsUsingSpeedLimit(speedID)
		if err != nil {
			return []string{fmt.Sprintf("查询关联转发失败: %v", err)}
		}
		for i := range forwards {
			f := &forwards[i]
			wList, syncErr := h.syncForwardServicesWithWarnings(f, "UpdateService", true)
			warnings = append(warnings, wList...)
			if syncErr != nil {
				warnings = append(warnings, fmt.Sprintf("转发 %s 同步限速失败: %v", f.Name, syncErr))
			}
		}
		return warnings
	}
	if newStatus != 1 {
		return warnings
	}
	nodeIDs, err := h.repo.ListEntryNodeIDsUsingSpeedLimit(speedID)
	if err != nil {
		return []string{fmt.Sprintf("查询关联服务器失败: %v", err)}
	}
	for _, nodeID := range nodeIDs {
		if err := h.ensureNodeSpeedLimiter(nodeID, speedID, speedMbps); err != nil {
			nodeName := fmt.Sprintf("#%d", nodeID)
			if node, nErr := h.getNodeRecord(nodeID); nErr == nil && node != nil && strings.TrimSpace(node.Name) != "" {
				nodeName = node.Name
			}
			if isNodeOfflineOrTimeoutError(err) {
				warnings = append(warnings, fmt.Sprintf("服务器 %s 不在线，上线后将自动同步限速", nodeName))
			} else {
				warnings = append(warnings, fmt.Sprintf("服务器 %s 更新限速失败: %v", nodeName, err))
			}
		}
	}
	return warnings
}

func (h *Handler) speedLimitDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	existing, err := h.repo.GetSpeedLimitByID(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if existing == nil {
		response.WriteJSON(w, response.ErrDefault("限速规则不存在"))
		return
	}
	utCount, fwdCount, err := h.repo.CountSpeedLimitUsage(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if utCount > 0 || fwdCount > 0 {
		response.WriteJSON(w, response.ErrDefault("该限速规则正在使用中，请先取消分配"))
		return
	}
	if err := h.repo.DeleteSpeedLimit(id); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if h.wsServer != nil {
		if nodeIDs, listErr := h.repo.ListOnlineNodeIDs(); listErr == nil {
			for _, nodeID := range nodeIDs {
				_ = h.deleteNodeSpeedLimiter(nodeID, id)
			}
		}
	}
	response.WriteJSON(w, response.OKEmpty())
}
