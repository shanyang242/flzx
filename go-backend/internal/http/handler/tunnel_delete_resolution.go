package handler

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go-backend/internal/http/response"
)

const tunnelDeletePreviewSampleLimit = 5

const (
	tunnelDeleteActionEmpty          = "delete_empty"
	tunnelDeleteActionReplace        = "replace"
	tunnelDeleteActionDeleteForwards = "delete_forwards"
)

var (
	errTunnelPreviewChanged      = errors.New("隧道关联规则已变化或缺少确认，请重新预览")
	errInvalidTunnelDeleteTarget = errors.New("invalid tunnel delete target")
)

type tunnelDeleteForwardPreviewItem struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	UserID   int64  `json:"userId"`
	UserName string `json:"userName"`
	InPort   int    `json:"inPort"`
}

type tunnelDeletePreviewData struct {
	PreviewVersion string                           `json:"previewVersion"`
	TunnelID       int64                            `json:"tunnelId"`
	TunnelName     string                           `json:"tunnelName"`
	ForwardCount   int                              `json:"forwardCount"`
	SampleForwards []tunnelDeleteForwardPreviewItem `json:"sampleForwards"`
}

type tunnelBatchDeletePreviewData struct {
	TunnelCount       int                       `json:"tunnelCount"`
	TotalForwardCount int                       `json:"totalForwardCount"`
	Items             []tunnelDeletePreviewData `json:"items"`
}

type tunnelDeleteWithForwardsRequest struct {
	PreviewVersion string `json:"previewVersion"`
	ID             int64  `json:"id"`
	Action         string `json:"action"`
	TargetTunnelID int64  `json:"targetTunnelId"`
}

type tunnelBatchDeleteWithForwardsRequest struct {
	PreviewVersions map[int64]string `json:"previewVersions"`
	IDs             []int64          `json:"ids"`
	Action          string           `json:"action"`
	TargetTunnelID  int64            `json:"targetTunnelId"`
}

type tunnelDeleteWithForwardsResult struct {
	ForwardCount        int      `json:"forwardCount"`
	MigratedCount       int      `json:"migratedCount"`
	DeletedForwardCount int      `json:"deletedForwardCount"`
	PortAdjustedCount   int      `json:"portAdjustedCount"`
	Warnings            []string `json:"warnings,omitempty"`
}

type tunnelBatchDeleteWithForwardsResult struct {
	SuccessCount        int                  `json:"successCount"`
	FailCount           int                  `json:"failCount"`
	Failures            []batchFailureDetail `json:"failures,omitempty"`
	DeletedForwardCount int                  `json:"deletedForwardCount"`
	MigratedCount       int                  `json:"migratedCount"`
	PortAdjustedCount   int                  `json:"portAdjustedCount"`
	Warnings            []string             `json:"warnings,omitempty"`
}

type tunnelForwardMigrationPlan struct {
	forward        *forwardRecord
	oldPorts       []forwardPortRecord
	targetTunnelID int64
	targetPort     int
	targetNodes    []int64
	keptNodeIDs    []int64
	removedNodeIDs []int64
	portAdjusted   bool
}

func (h *Handler) tunnelDeletePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	id := idFromBody(r, w)
	if id <= 0 {
		return
	}

	preview, err := h.buildTunnelDeletePreview(id)
	if err != nil {
		if strings.Contains(err.Error(), "不存在") {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	response.WriteJSON(w, response.OK(preview))
}

func (h *Handler) tunnelBatchDeletePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	normalizedIDs, err := validateBatchIDs(req.IDs)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	preview, err := h.buildTunnelBatchDeletePreview(normalizedIDs)
	if err != nil {
		if strings.Contains(err.Error(), "不存在") {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	response.WriteJSON(w, response.OK(preview))
}

func (h *Handler) tunnelDeleteWithForwards(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req tunnelDeleteWithForwardsRequest
	if err := decodeJSON(r.Body, &req); err != nil || req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}

	action, err := normalizeTunnelDeleteAction(req.Action)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if action == tunnelDeleteActionReplace {
		if _, _, authErr := userRoleFromRequest(r); authErr != nil {
			response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
			return
		}
	}

	result, failures, err := h.processTunnelDeleteWithForwards(req.ID, action, req.TargetTunnelID, req.PreviewVersion)
	if err != nil {
		if errors.Is(err, errTunnelPreviewChanged) {
			response.WriteJSON(w, response.Err(409, err.Error()))
			return
		}
		if err == errInvalidTunnelDeleteTarget {
			response.WriteJSON(w, response.ErrDefault("目标隧道不能为空"))
			return
		}
		if strings.Contains(err.Error(), "目标隧道不能与当前隧道相同") || strings.Contains(err.Error(), "目标隧道不存在") || strings.Contains(err.Error(), "目标隧道已禁用") || strings.Contains(err.Error(), "隧道不存在") {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if len(failures) > 0 {
		response.WriteJSON(w, response.R{
			Code: -2,
			Msg:  "部分规则迁移失败",
			TS:   time.Now().UnixMilli(),
			Data: batchOperationResult{SuccessCount: 0, FailCount: len(failures), Failures: failures},
		})
		return
	}

	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) tunnelBatchDeleteWithForwards(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req tunnelBatchDeleteWithForwardsRequest
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	normalizedIDs, err := validateBatchIDs(req.IDs)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	action, err := normalizeTunnelDeleteAction(req.Action)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if action == tunnelDeleteActionReplace {
		if _, _, authErr := userRoleFromRequest(r); authErr != nil {
			response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
			return
		}
	}

	if action == tunnelDeleteActionReplace {
		if req.TargetTunnelID <= 0 {
			response.WriteJSON(w, response.ErrDefault("目标隧道不能为空"))
			return
		}
		for _, id := range normalizedIDs {
			if id == req.TargetTunnelID {
				response.WriteJSON(w, response.ErrDefault("目标隧道不能包含在删除列表中"))
				return
			}
		}
	}

	result := tunnelBatchDeleteWithForwardsResult{}
	for _, tunnelID := range normalizedIDs {
		tunnelName, _ := h.repo.GetTunnelName(tunnelID)
		singleResult, failures, processErr := h.processTunnelDeleteWithForwards(tunnelID, action, req.TargetTunnelID, req.PreviewVersions[tunnelID])
		if processErr != nil {
			result.FailCount++
			result.Failures = appendBatchFailure(result.Failures, tunnelID, tunnelName, processErr)
			continue
		}
		if len(failures) > 0 {
			result.FailCount++
			result.Failures = appendBatchFailureReason(
				result.Failures,
				tunnelID,
				tunnelName,
				summarizeTunnelDeleteRuleFailures(failures),
			)
			continue
		}

		result.SuccessCount++
		result.DeletedForwardCount += singleResult.DeletedForwardCount
		result.MigratedCount += singleResult.MigratedCount
		result.PortAdjustedCount += singleResult.PortAdjustedCount
		if len(singleResult.Warnings) > 0 {
			result.Warnings = append(result.Warnings, singleResult.Warnings...)
		}
	}

	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) buildTunnelDeletePreview(tunnelID int64) (*tunnelDeletePreviewData, error) {
	if _, err := h.getTunnelRecord(tunnelID); err != nil {
		return nil, err
	}

	tunnelName, err := h.repo.GetTunnelName(tunnelID)
	if err != nil {
		return nil, err
	}

	forwards, err := h.listForwardsByTunnel(tunnelID)
	if err != nil {
		return nil, err
	}

	samples := make([]tunnelDeleteForwardPreviewItem, 0, minInt(len(forwards), tunnelDeletePreviewSampleLimit))
	for i, forward := range forwards {
		if i >= tunnelDeletePreviewSampleLimit {
			break
		}
		ports, portsErr := h.listForwardPorts(forward.ID)
		if portsErr != nil {
			return nil, portsErr
		}
		inPort := 0
		if len(ports) > 0 {
			inPort = ports[0].Port
		}
		samples = append(samples, tunnelDeleteForwardPreviewItem{
			ID:       forward.ID,
			Name:     forward.Name,
			UserID:   forward.UserID,
			UserName: forward.UserName,
			InPort:   inPort,
		})
	}

	return &tunnelDeletePreviewData{
		PreviewVersion: tunnelDependencyVersion(tunnelID, forwards),
		TunnelID:       tunnelID,
		TunnelName:     tunnelName,
		ForwardCount:   len(forwards),
		SampleForwards: samples,
	}, nil
}

func (h *Handler) buildTunnelBatchDeletePreview(ids []int64) (*tunnelBatchDeletePreviewData, error) {
	items := make([]tunnelDeletePreviewData, 0, len(ids))
	totalForwardCount := 0
	for _, id := range ids {
		preview, err := h.buildTunnelDeletePreview(id)
		if err != nil {
			return nil, err
		}
		items = append(items, *preview)
		totalForwardCount += preview.ForwardCount
	}
	return &tunnelBatchDeletePreviewData{
		TunnelCount:       len(items),
		TotalForwardCount: totalForwardCount,
		Items:             items,
	}, nil
}

func normalizeTunnelDeleteAction(action string) (string, error) {
	normalized := strings.TrimSpace(action)
	if normalized == "" {
		return tunnelDeleteActionEmpty, nil
	}
	if normalized != tunnelDeleteActionEmpty && normalized != tunnelDeleteActionReplace && normalized != tunnelDeleteActionDeleteForwards {
		return "", errors.New("invalid tunnel delete action")
	}
	return normalized, nil
}

func summarizeTunnelDeleteRuleFailures(failures []batchFailureDetail) string {
	if len(failures) == 0 {
		return "未知错误"
	}
	parts := make([]string, 0, minInt(len(failures), 3))
	for i, failure := range failures {
		if i >= 3 {
			break
		}
		name := strings.TrimSpace(failure.Name)
		if name == "" {
			name = fmt.Sprintf("规则 #%d", failure.ID)
		}
		parts = append(parts, fmt.Sprintf("%s: %s", name, strings.TrimSpace(failure.Reason)))
	}
	if len(failures) > 3 {
		parts = append(parts, fmt.Sprintf("另有 %d 条规则失败", len(failures)-3))
	}
	return strings.Join(parts, "；")
}

// ListForwardsByTunnel returns the entire dependency set in ascending ID order.
// The short list shown in the dialog is only a sample.
func tunnelDependencyVersion(id int64, forwards []forwardRecord) string {
	digest := sha256.New()
	fmt.Fprintf(digest, "tunnel/%d", id)
	for _, f := range forwards {
		fmt.Fprintf(digest, "/%d", f.ID)
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}

func (h *Handler) processTunnelDeleteWithForwards(tunnelID int64, action string, targetTunnelID int64, version string) (tunnelDeleteWithForwardsResult, []batchFailureDetail, error) {
	if _, err := h.getTunnelRecord(tunnelID); err != nil {
		return tunnelDeleteWithForwardsResult{}, nil, err
	}
	forwards, err := h.listForwardsByTunnel(tunnelID)
	if err != nil {
		return tunnelDeleteWithForwardsResult{}, nil, err
	}
	result := tunnelDeleteWithForwardsResult{ForwardCount: len(forwards)}
	if (version != "" || len(forwards) > 0) && version != tunnelDependencyVersion(tunnelID, forwards) {
		return result, nil, errTunnelPreviewChanged
	}
	if len(forwards) == 0 || action == tunnelDeleteActionEmpty {
		return result, nil, h.deleteTunnelAndCleanup(tunnelID)
	}
	if action == tunnelDeleteActionDeleteForwards {
		if err := h.deleteTunnelByID(tunnelID, version); err != nil {
			return result, nil, err
		}
		result.DeletedForwardCount = len(forwards)
		return result, nil, nil
	}
	if targetTunnelID <= 0 {
		return tunnelDeleteWithForwardsResult{}, nil, errInvalidTunnelDeleteTarget
	}
	if targetTunnelID == tunnelID {
		return tunnelDeleteWithForwardsResult{}, nil, errors.New("目标隧道不能与当前隧道相同")
	}
	return h.processTunnelDeleteReplaceAction(tunnelID, targetTunnelID, result, forwards)
}

func (h *Handler) processTunnelDeleteReplaceAction(tunnelID, targetTunnelID int64, result tunnelDeleteWithForwardsResult, forwards []forwardRecord) (tunnelDeleteWithForwardsResult, []batchFailureDetail, error) {
	targetTunnel, err := h.getTunnelRecord(targetTunnelID)
	if err != nil {
		return tunnelDeleteWithForwardsResult{}, nil, errors.New("目标隧道不存在")
	}
	if targetTunnel.Status != 1 {
		return tunnelDeleteWithForwardsResult{}, nil, errors.New("目标隧道已禁用")
	}

	plans, failures, err := h.planTunnelDeleteForwardMigrations(forwards, targetTunnelID)
	if err != nil {
		return tunnelDeleteWithForwardsResult{}, nil, err
	}
	if len(failures) > 0 {
		return tunnelDeleteWithForwardsResult{}, failures, nil
	}

	for _, plan := range plans {
		if !h.beginForwardSave(plan.forward.ID) {
			return tunnelDeleteWithForwardsResult{}, nil, errors.New("关联转发正在保存，请稍后重试")
		}
		defer h.finishForwardSave(plan.forward.ID)
	}
	// Recheck after reserving the selected rules. Final deletion separately
	// requires an empty source, including any rules added during the RPCs.
	current, err := h.listForwardsByTunnel(tunnelID)
	if err != nil {
		return result, nil, err
	}
	if tunnelDependencyVersion(tunnelID, current) != tunnelDependencyVersion(tunnelID, forwards) {
		return result, nil, errTunnelPreviewChanged
	}
	// A later failure can still roll back every earlier migration. Keep the
	// source listeners reserved until the entire batch has committed.
	var reservations []uint64
	defer func() { h.releaseForwardPortsList(reservations) }()
	for _, plan := range plans {
		reservations = append(reservations, h.reserveForwardPorts(plan.forward.ID, plan.oldPorts))
	}
	portAdjustedCount := 0
	warnings, execErr, execFailure := h.executeTunnelDeleteForwardMigrations(plans)
	for _, plan := range plans {
		if plan.portAdjusted {
			portAdjustedCount++
		}
	}
	if execErr != nil {
		failures = append(failures, execFailure)
		return tunnelDeleteWithForwardsResult{}, failures, nil
	}

	if err := h.deleteTunnelAndCleanup(tunnelID); err != nil {
		rbErr := h.rollbackTunnelForwardMigrationPlans(plans)
		_ = h.redeployTunnelAndForwards(tunnelID)
		return tunnelDeleteWithForwardsResult{}, nil, errors.Join(err, rbErr)
	}

	result.MigratedCount = len(plans)
	result.PortAdjustedCount = portAdjustedCount
	if len(warnings) > 0 {
		result.Warnings = warnings
	}
	return result, nil, nil
}

func (h *Handler) planTunnelDeleteForwardMigrations(forwards []forwardRecord, targetTunnelID int64) ([]tunnelForwardMigrationPlan, []batchFailureDetail, error) {
	entryNodes, err := h.tunnelEntryNodeIDs(targetTunnelID)
	if err != nil {
		return nil, nil, err
	}
	if len(entryNodes) == 0 {
		return nil, nil, errors.New("目标隧道缺少入口服务器")
	}

	plannedByUser := make(map[int64]int64)
	plans := make([]tunnelForwardMigrationPlan, 0, len(forwards))
	failures := make([]batchFailureDetail, 0)
	reservedPorts := make(map[int64]map[int]bool)

	for _, forward := range forwards {
		plan, planErr := h.planSingleTunnelDeleteForwardMigration(&forward, targetTunnelID, entryNodes, reservedPorts, plannedByUser[forward.UserID])
		if planErr != nil {
			failures = appendBatchFailure(failures, forward.ID, forward.Name, planErr)
			continue
		}
		plannedByUser[forward.UserID]++
		plans = append(plans, plan)
	}

	return plans, failures, nil
}

func (h *Handler) planSingleTunnelDeleteForwardMigration(forward *forwardRecord, targetTunnelID int64, targetEntryNodes []int64, reservedPorts map[int64]map[int]bool, planned int64) (tunnelForwardMigrationPlan, error) {
	if forward == nil {
		return tunnelForwardMigrationPlan{}, errors.New("转发不存在")
	}

	oldPorts, err := h.listForwardPorts(forward.ID)
	if err != nil {
		return tunnelForwardMigrationPlan{}, err
	}
	if len(oldPorts) == 0 {
		return tunnelForwardMigrationPlan{}, errors.New("转发入口端口不存在")
	}

	targetPort := pickForwardPortFromRecords(oldPorts)
	if targetPort <= 0 {
		targetPort = h.pickTunnelPort(targetTunnelID)
	}
	if targetPort <= 0 {
		return tunnelForwardMigrationPlan{}, errors.New("入口服务器没有共同的可用端口")
	}

	hasCustomInIP := false
	for _, oldPort := range oldPorts {
		if strings.TrimSpace(oldPort.InIP) != "" {
			hasCustomInIP = true
			break
		}
	}
	if hasCustomInIP && len(targetEntryNodes) > 1 {
		return tunnelForwardMigrationPlan{}, errors.New("多入口隧道的转发不支持保留自定义监听IP，请先手动调整该规则")
	}

	if err := h.validateForwardPortOnEntryNodes(targetEntryNodes, targetPort, forward.ID); err != nil {
		return tunnelForwardMigrationPlan{}, err
	}
	for _, nodeID := range targetEntryNodes {
		if reservedOnNode, ok := reservedPorts[nodeID]; ok && reservedOnNode[targetPort] {
			return tunnelForwardMigrationPlan{}, fmt.Errorf("目标隧道入口服务器端口 %d 已被本次迁移中的其他规则占用", targetPort)
		}
	}

	if err := h.checkForwardMigrationOwner(h.repo, forward, targetTunnelID, planned); err != nil {
		return tunnelForwardMigrationPlan{}, err
	}
	for _, nodeID := range targetEntryNodes {
		reservedOnNode := reservedPorts[nodeID]
		if reservedOnNode == nil {
			reservedOnNode = make(map[int]bool)
			reservedPorts[nodeID] = reservedOnNode
		}
		reservedOnNode[targetPort] = true
	}

	oldNodeIDs := forwardPortNodeIDs(oldPorts)
	newNodeIDs := uniqueInt64s(targetEntryNodes)
	removedNodeIDs := diffInt64s(oldNodeIDs, newNodeIDs)
	keptNodeIDs := diffInt64s(oldNodeIDs, removedNodeIDs)

	previousPort := oldPorts[0].Port

	return tunnelForwardMigrationPlan{
		forward:        forward,
		oldPorts:       oldPorts,
		targetTunnelID: targetTunnelID,
		targetPort:     targetPort,
		targetNodes:    targetEntryNodes,
		keptNodeIDs:    keptNodeIDs,
		removedNodeIDs: removedNodeIDs,
		portAdjusted:   previousPort > 0 && previousPort != targetPort,
	}, nil
}

func (h *Handler) executeTunnelDeleteForwardMigrations(plans []tunnelForwardMigrationPlan) ([]string, error, batchFailureDetail) {
	warnings := make([]string, 0)
	completed := make([]tunnelForwardMigrationPlan, 0, len(plans))

	for _, plan := range plans {
		migrationWarnings, err := h.applyTunnelDeleteForwardMigration(plan)
		if err != nil {
			err = errors.Join(err, h.rollbackTunnelForwardMigrationPlans(completed))
			return warnings, err, batchFailureDetail{ID: plan.forward.ID, Name: plan.forward.Name, Reason: normalizeBatchFailureReason(errString(err))}
		}
		warnings = append(warnings, migrationWarnings...)
		completed = append(completed, plan)
	}

	return warnings, nil, batchFailureDetail{}
}

func (h *Handler) applyTunnelDeleteForwardMigration(plan tunnelForwardMigrationPlan) ([]string, error) {
	if plan.forward == nil {
		return nil, errors.New("转发不存在")
	}

	err := func() error {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		if err := h.validateForwardPortOnEntryNodes(plan.targetNodes, plan.targetPort, plan.forward.ID); err != nil {
			return err
		}
		return h.saveForwardChange(plan.forward, plan.targetTunnelID, forwardPortEntries(plan.targetNodes, plan.targetPort, ""), nil)
	}()
	if err != nil {
		return nil, err
	}
	warnings, err := h.deployForwardChange(plan.forward, plan.oldPorts, plan.keptNodeIDs, plan.removedNodeIDs)
	if err != nil {
		err = errors.Join(err, h.rollbackForwardMutation(plan.forward, plan.oldPorts))
	}
	return warnings, err
}

func (h *Handler) rollbackTunnelForwardMigrationPlans(plans []tunnelForwardMigrationPlan) error {
	var failures []error
	for i := len(plans) - 1; i >= 0; i-- {
		plan := plans[i]
		if err := h.rollbackForwardMutation(plan.forward, plan.oldPorts); err != nil {
			failures = append(failures, fmt.Errorf("转发 %d 回滚失败: %w", plan.forward.ID, err))
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) deleteTunnelAndCleanup(tunnelID int64) error {
	return h.deleteTunnelByID(tunnelID, "")
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
