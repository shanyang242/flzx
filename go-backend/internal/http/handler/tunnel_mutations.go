package handler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/portrange"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"

	"gorm.io/gorm"
)

const (
	tunnelFlowSingleDirection = 1
	tunnelFlowBothDirections  = 2
	maxTunnelTrafficRatio     = 100.0
)

func parseTunnelFlowBilling(req map[string]interface{}, defaultFlow int64, defaultRatio float64) (int64, float64, error) {
	flow := defaultFlow
	if flow != tunnelFlowSingleDirection && flow != tunnelFlowBothDirections {
		flow = tunnelFlowSingleDirection
	}
	if rawFlow, exists := req["flow"]; exists && rawFlow != nil {
		parsed := asInt64(rawFlow, -1)
		if parsed != tunnelFlowSingleDirection && parsed != tunnelFlowBothDirections {
			return 0, 0, errors.New("流量计算方式只能是单向(1)或双向(2)")
		}
		flow = parsed
	}

	ratio := defaultRatio
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 || ratio > maxTunnelTrafficRatio {
		ratio = 1.0
	}
	if rawRatio, exists := req["trafficRatio"]; exists && rawRatio != nil {
		parsed, ok := parseFloatValue(rawRatio)
		if !ok || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > maxTunnelTrafficRatio {
			return 0, 0, errors.New("流量倍率必须在 0–100 之间")
		}
		ratio = parsed
	}

	return flow, ratio, nil
}

func parseFloatValue(v interface{}) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func (h *Handler) tunnelCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	flow, trafficRatio, err := parseTunnelFlowBilling(req, tunnelFlowSingleDirection, 1.0)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	name := asString(req["name"])
	if name == "" {
		response.WriteJSON(w, response.ErrDefault("隧道名称不能为空"))
		return
	}
	nameDup, err := h.repo.TunnelNameExists(name)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if nameDup {
		response.WriteJSON(w, response.ErrDefault("隧道名称重复"))
		return
	}

	typeVal := asInt(req["type"], 1)
	if typeVal != 1 {
		response.WriteJSON(w, response.ErrDefault("当前仅支持端口转发隧道"))
		return
	}
	status := asInt(req["status"], 1)
	inIP := asString(req["inIp"])
	ipPreference := asString(req["ipPreference"])
	now := time.Now().UnixMilli()
	inx := h.repo.NextIndex("tunnel")

	tx := h.repo.BeginTx()
	if tx.Error != nil {
		response.WriteJSON(w, response.Err(-2, tx.Error.Error()))
		return
	}
	defer func() { tx.Rollback() }()

	runtimeState, err := h.prepareTunnelCreateState(tx, req, 0)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	runtimeState.IPPreference = ipPreference
	if strings.TrimSpace(inIP) == "" {
		inIP = buildTunnelInIP(runtimeState.InNodes, runtimeState.Nodes, ipPreference)
	}

	tunnelID, err := h.repo.CreateTunnelTx(tx, name, trafficRatio, flow, now, status, nullableText(inIP), inx, ipPreference)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := h.replaceTunnelChainsTx(tx, tunnelID, req); err != nil {
		tx.Rollback()
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := tx.Commit().Error; err != nil {
		tx.Rollback()
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) tunnelGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	items, err := h.repo.ListTunnels()
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	for _, it := range items {
		if asInt64(it["id"], 0) == id {
			response.WriteJSON(w, response.OK(it))
			return
		}
	}
	response.WriteJSON(w, response.ErrDefault("隧道不存在"))
}

func (h *Handler) tunnelUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	id := asInt64(req["id"], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("隧道ID不能为空"))
		return
	}
	typeVal := asInt(req["type"], 1)
	if typeVal != 1 {
		response.WriteJSON(w, response.ErrDefault("当前仅支持端口转发隧道"))
		return
	}
	ipPreference := asString(req["ipPreference"])
	oldEntryNodeIDs, err := h.tunnelEntryNodeIDs(id)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	oldTunnel, err := h.getTunnelRecord(id)
	if err != nil || oldTunnel == nil {
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
		return
	}
	flow, trafficRatio, err := parseTunnelFlowBilling(req, oldTunnel.Flow, oldTunnel.TrafficRatio)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	now := time.Now().UnixMilli()

	// Check the complete request and known database constraints before changing
	// any existing listener.
	validationTx := h.repo.BeginTx()
	if validationTx.Error != nil {
		response.WriteJSON(w, response.Err(-2, validationTx.Error.Error()))
		return
	}
	defer validationTx.Rollback()
	runtimeState, err := h.prepareTunnelCreateState(validationTx, req, id)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	runtimeState.TunnelID = id
	runtimeState.IPPreference = ipPreference
	entryNodeIDs := make([]int64, 0, len(runtimeState.InNodes))
	for _, inNode := range runtimeState.InNodes {
		if inNode.NodeID > 0 {
			entryNodeIDs = append(entryNodeIDs, inNode.NodeID)
		}
	}

	if err := h.validateTunnelEntryPortConflictsForNewEntriesTx(validationTx, id, oldEntryNodeIDs, entryNodeIDs); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	inIp := buildTunnelInIP(runtimeState.InNodes, runtimeState.Nodes, ipPreference)

	if err := h.repo.UpdateTunnelTx(validationTx, id, asString(req["name"]),
		flow, trafficRatio, asInt(req["status"], 1),
		inIp, ipPreference, now); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := h.validateTunnelChainReplacementTx(validationTx, runtimeState); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if err := validationTx.Rollback().Error; err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	var (
		oldTunnelModel  *model.Tunnel
		oldChains       []model.ChainTunnel
		oldForwardPorts map[int64][]forwardPortRecord
		reservedTokens  []uint64
		newEntryNodeIDs = uniqueInt64s(entryNodeIDs)
		validationErr   error
		updateErr       error
	)
	defer func() {
		if len(reservedTokens) > 0 {
			h.releaseForwardPortsList(reservedTokens)
		}
	}()

	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

		freshOldEntryNodeIDs, err := h.tunnelEntryNodeIDs(id)
		if err != nil {
			validationErr = err
			return
		}
		oldEntryNodeIDs = freshOldEntryNodeIDs

		oldTunnelModel, err = h.repo.GetTunnelModel(id)
		if err != nil {
			updateErr = err
			return
		}
		if oldTunnelModel == nil {
			validationErr = errors.New("隧道不存在")
			return
		}
		oldChains, err = h.repo.ListChainTunnelsByTunnel(id)
		if err != nil {
			updateErr = err
			return
		}
		entriesChanged := !sameInt64Set(oldEntryNodeIDs, newEntryNodeIDs)

		tx := h.repo.BeginTx()
		if tx.Error != nil {
			updateErr = tx.Error
			return
		}
		committed := false
		defer func() {
			if !committed {
				tx.Rollback()
				if len(reservedTokens) > 0 {
					h.releaseForwardPortsList(reservedTokens)
					reservedTokens = nil
				}
			}
		}()

		txRepo := h.repo.WithTx(tx)
		if entriesChanged {
			oldForwards, err := txRepo.ListForwardsByTunnel(id)
			if err != nil {
				updateErr = err
				return
			}
			oldForwardIDs := make([]int64, 0, len(oldForwards))
			for i := range oldForwards {
				oldForwardIDs = append(oldForwardIDs, oldForwards[i].ID)
			}
			oldForwardPorts, err = txRepo.ListForwardPortsByForwardIDs(oldForwardIDs)
			if err != nil {
				updateErr = err
				return
			}
		}

		if err := h.repo.UpdateTunnelTx(
			tx,
			id,
			asString(req["name"]),
			flow,
			trafficRatio,
			asInt(req["status"], 1),
			inIp,
			ipPreference,
			now,
		); err != nil {
			updateErr = err
			return
		}

		if err := h.repo.DeleteChainTunnelsByTunnelTx(tx, id); err != nil {
			updateErr = err
			return
		}
		if err := h.replaceTunnelChainsTx(tx, id, req); err != nil {
			updateErr = err
			return
		}

		if entriesChanged {
			if err := h.validateTunnelEntryPortConflictsForNewEntriesTx(tx, id, oldEntryNodeIDs, newEntryNodeIDs); err != nil {
				validationErr = err
				return
			}
			// Keep the new entry list and every per-node port change atomic while respecting in-flight reservations.
			if err := h.syncTunnelForwardsEntryPortsWithRepo(txRepo, id, newEntryNodeIDs); err != nil {
				validationErr = err
				return
			}
			for fid, fps := range oldForwardPorts {
				if tok := h.reserveForwardPorts(fid, fps); tok != 0 {
					reservedTokens = append(reservedTokens, tok)
				}
			}
		}

		if err := tx.Commit().Error; err != nil {
			updateErr = err
			return
		}
		committed = true
	}()
	if validationErr != nil {
		response.WriteJSON(w, response.ErrDefault(validationErr.Error()))
		return
	}
	if updateErr != nil {
		response.WriteJSON(w, response.Err(-2, updateErr.Error()))
		return
	}

	// realm renders whole nodes: re-render both old and new entry nodes so
	// removed entries drop their listeners and added/updated entries apply.
	allAffectedNodes := uniqueInt64s(append(append([]int64{}, oldEntryNodeIDs...), newEntryNodeIDs...))
	warnings, err := h.syncRealmNodes(allAffectedNodes, realmRenderOptions{})
	if err != nil {
		if rbErr := h.rollbackTunnelUpdateWithPortRelease(oldTunnelModel, oldChains, oldForwardPorts, allAffectedNodes, &reservedTokens); rbErr != nil {
			response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("%v（回滚失败：%v）", err, rbErr)))
			return
		}
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if len(warnings) > 0 {
		response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": warnings}))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) rollbackTunnelUpdateWithPortRelease(oldTunnel *model.Tunnel, oldChains []model.ChainTunnel, oldForwardPorts map[int64][]forwardPortRecord, affectedNodes []int64, reservedTokens *[]uint64) error {
	if h == nil || h.repo == nil || oldTunnel == nil {
		if h != nil && reservedTokens != nil && len(*reservedTokens) > 0 {
			h.releaseForwardPortsList(*reservedTokens)
			*reservedTokens = nil
		}
		return nil
	}
	var dbErr error
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		defer func() {
			if reservedTokens != nil && len(*reservedTokens) > 0 {
				h.releaseForwardPortsList(*reservedTokens)
				*reservedTokens = nil
			}
		}()
		for fid, fps := range oldForwardPorts {
			for _, fp := range fps {
				if fp.NodeID <= 0 || fp.Port <= 0 {
					continue
				}
				if h.isForwardPortReservedByOther(fp.NodeID, fp.Port, fid) {
					dbErr = fmt.Errorf("%w: %s 端口 %d 已被其他转发占用", repo.ErrForwardPortConflict, nodeLabelWithRepo(h.repo, fp.NodeID), fp.Port)
					return
				}
			}
		}
		dbErr = h.repo.RollbackTunnelUpdate(oldTunnel, oldChains, oldForwardPorts)
	}()
	if dbErr != nil {
		log.Printf("rollback tunnel update db failed tunnel_id=%d err=%v", oldTunnel.ID, dbErr)
		return dbErr
	}
	if syncErr := h.syncRealmNodesBestEffort(affectedNodes, realmRenderOptions{}); syncErr != nil {
		log.Printf("rollback tunnel update node sync failed tunnel_id=%d err=%v", oldTunnel.ID, syncErr)
	}
	return nil
}

func sameInt64Set(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	m := make(map[int64]int, len(a))
	for _, v := range a {
		m[v]++
	}
	for _, v := range b {
		c, ok := m[v]
		if !ok || c <= 0 {
			return false
		}
		if c == 1 {
			delete(m, v)
			continue
		}
		m[v] = c - 1
	}
	return len(m) == 0
}

func pickForwardPortFromRecords(ports []forwardPortRecord) int {
	min := 0
	for _, fp := range ports {
		if fp.Port <= 0 {
			continue
		}
		if min == 0 || fp.Port < min {
			min = fp.Port
		}
	}
	return min
}

func forwardPortNodeIDs(ports []forwardPortRecord) []int64 {
	ids := make([]int64, 0, len(ports))
	for _, fp := range ports {
		if fp.NodeID <= 0 {
			continue
		}
		ids = append(ids, fp.NodeID)
	}
	return uniqueInt64s(ids)
}

func uniqueInt64s(input []int64) []int64 {
	if len(input) <= 1 {
		return input
	}
	seen := make(map[int64]struct{}, len(input))
	out := make([]int64, 0, len(input))
	for _, v := range input {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func diffInt64s(base, subtract []int64) []int64 {
	if len(base) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(subtract))
	for _, v := range subtract {
		seen[v] = struct{}{}
	}
	out := make([]int64, 0, len(base))
	for _, v := range base {
		if _, ok := seen[v]; ok {
			continue
		}
		out = append(out, v)
	}
	return uniqueInt64s(out)
}

func (h *Handler) validateTunnelEntryPortConflictsForNewEntriesTx(tx *gorm.DB, tunnelID int64, oldEntryNodeIDs, newEntryNodeIDs []int64) error {
	if h == nil || h.repo == nil || tx == nil || tunnelID <= 0 {
		return nil
	}

	addedNodeIDs := diffInt64s(newEntryNodeIDs, oldEntryNodeIDs)
	if len(addedNodeIDs) == 0 {
		return nil
	}

	forwards, err := h.repo.ListForwardsByTunnelTx(tx, tunnelID)
	if err != nil {
		return err
	}
	if len(forwards) == 0 {
		return nil
	}

	for i := range forwards {
		f := &forwards[i]
		if f == nil {
			continue
		}
		oldPorts, portsErr := h.repo.ListForwardPortsTx(tx, f.ID)
		if portsErr != nil {
			return portsErr
		}
		port := pickForwardPortFromRecords(oldPorts)
		if port <= 0 {
			continue
		}

		for _, nodeID := range addedNodeIDs {
			node, nodeErr := h.repo.GetNodeRecordTx(tx, nodeID)
			if nodeErr != nil {
				return nodeErr
			}

			if validateLocalNodePort(node, port) != nil {
				continue
			}
			if err := h.checkForwardPortAvailabilityWithRepo(h.repo.WithTx(tx), node, port, f.ID); err != nil {
				return fmt.Errorf("转发 %s 入口端口冲突: %w", f.Name, err)
			}
		}
	}

	return nil
}

func (h *Handler) syncTunnelForwardsEntryPorts(tunnelID int64, entryNodeIDs []int64) error {
	return h.syncTunnelForwardsEntryPortsWithRepo(h.repo, tunnelID, entryNodeIDs)
}

func (h *Handler) syncTunnelForwardsEntryPortsWithRepo(r *repo.Repository, tunnelID int64, entryNodeIDs []int64) error {
	entryNodeIDs = uniqueInt64s(entryNodeIDs)
	if len(entryNodeIDs) == 0 {
		return errors.New("隧道缺少入口服务器")
	}
	forwards, err := r.ListForwardsByTunnel(tunnelID)
	if err != nil {
		return err
	}
	allowInIP := len(entryNodeIDs) == 1
	for i := range forwards {
		f := &forwards[i]
		if f == nil {
			continue
		}
		oldPorts, err := r.ListForwardPorts(f.ID)
		if err != nil {
			return err
		}
		referencePort := pickForwardPortFromRecords(oldPorts)
		if referencePort <= 0 {
			// Recover pre-existing orphaned rules when a replacement entry is added.
			referencePort = h.pickCommonPortWithRepo(r, entryNodeIDs)
			if referencePort <= 0 {
				return fmt.Errorf("转发 %s 没有可用的入口端口", f.Name)
			}
		}

		// Build a map of existing node → port/inIP from old records.
		oldPortByNode := make(map[int64]forwardPortRecord)
		for _, fp := range oldPorts {
			if fp.NodeID > 0 {
				oldPortByNode[fp.NodeID] = fp
			}
		}

		entries := make([]forwardPortReplaceEntry, 0, len(entryNodeIDs))
		for _, nid := range entryNodeIDs {
			if existing, ok := oldPortByNode[nid]; ok && existing.Port > 0 {
				// Existing entry node: keep its current port.
				inIP := existing.InIP
				if !allowInIP {
					inIP = ""
				}
				entries = append(entries, forwardPortReplaceEntry{NodeID: nid, Port: existing.Port, InIP: inIP})
				continue
			}

			// New entry node: try to follow the reference port.
			port := h.resolvePortForNewEntryNodeWithRepo(r, nid, referencePort, f.ID)
			if port == 0 {
				return fmt.Errorf("转发 %s 在入口服务器 %d 上没有可用端口", f.Name, nid)
			}
			inIP := ""
			if allowInIP {
				// For single-entry tunnels, try to preserve inIP from old records.
				for _, fp := range oldPorts {
					if strings.TrimSpace(fp.InIP) != "" {
						inIP = fp.InIP
						break
					}
				}
			}
			entries = append(entries, forwardPortReplaceEntry{NodeID: nid, Port: port, InIP: inIP})
		}
		if err := r.ReplaceForwardPorts(f.ID, entries); err != nil {
			return err
		}
	}
	return nil
}

// resolvePortForNewEntryNode determines the port for a forward on a newly added
// entry node. It tries to reuse referencePort (from existing entries); if that
// port is out of range or already occupied, it picks a random available port
// for this specific node.
func (h *Handler) resolvePortForNewEntryNode(nodeID int64, referencePort int, forwardID int64) int {
	return h.resolvePortForNewEntryNodeWithRepo(h.repo, nodeID, referencePort, forwardID)
}

func (h *Handler) resolvePortForNewEntryNodeWithRepo(r *repo.Repository, nodeID int64, referencePort int, forwardID int64) int {
	node, err := r.GetNodeRecord(nodeID)
	if err != nil || node == nil {
		return 0
	}

	// Check if referencePort is within the node's allowed range.
	if validateLocalNodePort(node, referencePort) == nil {
		// In range — check availability (DB and in-flight port reservations).
		if h.checkForwardPortAvailabilityWithRepo(r, node, referencePort, forwardID) == nil {
			return referencePort
		}
	}

	return h.pickCommonPortWithRepo(r, []int64{nodeID})
}

func (h *Handler) tunnelDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	id := idFromBody(r, w)
	if id <= 0 {
		return
	}
	if err := h.deleteTunnelAndCleanup(id); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) tunnelDiagnose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	id := asInt64FromBodyKey(r, w, "tunnelId")
	if id <= 0 {
		return
	}
	actorUserID, actorRole, _ := userRoleFromRequest(r)
	if !h.acquireDiagnosisSlot(actorUserID, actorRole) {
		response.WriteJSON(w, response.Err(429, "诊断任务过多，请等待当前诊断完成"))
		return
	}
	defer h.releaseDiagnosisSlot(actorUserID)
	ctx, cancel := context.WithTimeout(r.Context(), diagnosisRequestTimeout)
	defer cancel()
	result, err := h.diagnoseTunnelRuntime(ctx, id)
	if err != nil {
		if strings.Contains(err.Error(), "不存在") || strings.Contains(err.Error(), "不完整") {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) tunnelUpdateOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req struct {
		Tunnels []repo.TunnelOrderUpdate `json:"tunnels"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if len(req.Tunnels) > maxOrderItems {
		response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("单次排序最多支持 %d 项", maxOrderItems)))
		return
	}
	if err := h.repo.UpdateTunnelOrders(req.Tunnels, time.Now().UnixMilli()); err != nil {
		if errors.Is(err, repo.ErrTunnelNotFound) {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) tunnelBatchDelete(w http.ResponseWriter, r *http.Request) {
	ids := idsFromBody(r, w)
	if ids == nil {
		return
	}
	success := 0
	fail := 0
	failures := make([]batchFailureDetail, 0)
	for _, id := range ids {
		tunnelName, _ := h.repo.GetTunnelName(id)
		if _, err := h.getTunnelRecord(id); err != nil {
			fail++
			failures = appendBatchFailure(failures, id, tunnelName, err)
			continue
		}
		if err := h.deleteTunnelAndCleanup(id); err != nil {
			fail++
			failures = appendBatchFailure(failures, id, tunnelName, err)
		} else {
			success++
		}
	}
	response.WriteJSON(w, response.OK(batchOperationResult{SuccessCount: success, FailCount: fail, Failures: failures}))
}

func (h *Handler) redeployTunnelAndForwards(tunnelID int64) error {
	_, err := h.redeployTunnelWithWarnings(tunnelID)
	return err
}

func (h *Handler) redeployTunnelWithWarnings(tunnelID int64) ([]string, error) {
	if _, err := h.getTunnelRecord(tunnelID); err != nil {
		return nil, err
	}
	nodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		return nil, err
	}
	return h.syncRealmNodes(nodes, realmRenderOptions{})
}

func (h *Handler) tunnelBatchRedeploy(w http.ResponseWriter, r *http.Request) {
	ids := idsFromBody(r, w)
	if ids == nil {
		return
	}
	var result batchOperationResult
	for _, tunnelID := range ids {
		warnings, err := h.redeployTunnelWithWarnings(tunnelID)
		var name string
		if err != nil {
			name, _ = h.repo.GetTunnelName(tunnelID)
		}
		result.recordDeployment(tunnelID, name, warnings, err)
	}
	response.WriteJSON(w, response.OK(result))
}

// An absent version permits only an empty tunnel. Check membership and
// cascade in one transaction, serializing with new port allocations.
func (h *Handler) deleteTunnelByID(id int64, version string) error {
	if h == nil || h.repo == nil {
		return errors.New("repository not initialized")
	}
	err := func() error {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		return h.repo.Transaction(func(tx *repo.Repository) error {
			tunnel, err := tx.GetTunnelRecord(id)
			if err != nil {
				return err
			}
			if tunnel == nil {
				return repo.ErrTunnelNotFound
			}
			forwards, err := tx.ListForwardsByTunnel(id)
			if err != nil {
				return err
			}
			if version == "" && len(forwards) != 0 || version != "" && version != tunnelDependencyVersion(id, forwards) {
				return errTunnelPreviewChanged
			}
			for _, f := range forwards {
				if !h.beginForwardSave(f.ID) {
					return errForwardSaveBusy
				}
				defer h.finishForwardSave(f.ID)
			}
			return tx.DeleteTunnelCascade(id)
		})
	}()
	if err != nil {
		return err
	}
	h.retryForwardCleanups()
	return nil
}

func (h *Handler) tunnelEntryNodeIDs(tunnelID int64) ([]int64, error) {
	return h.repo.TunnelEntryNodeIDs(tunnelID)
}

func (h *Handler) pickTunnelPort(tunnelID int64) int {
	entries, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		return 0
	}
	return h.pickCommonPort(entries)
}

func (h *Handler) pickCommonPort(entries []int64) int {
	return h.pickCommonPortWithRepo(h.repo, entries)
}

func (h *Handler) pickCommonPortWithRepo(r *repo.Repository, entries []int64) int {
	if len(entries) == 0 || r == nil {
		return 0
	}
	common := portrange.Parse("")
	used := make(map[int]bool)
	for _, id := range entries {
		spec, err := r.GetNodePortRange(id)
		if err != nil {
			return 0
		}
		if strings.TrimSpace(spec) == "" {
			spec = "1000-65535"
		}
		common = common.Intersect(portrange.Parse(spec))
		if len(common) == 0 {
			return 0
		}
		nodeUsed, err := r.GetUsedPortsOnNodeAsMap(id)
		if err != nil {
			return 0
		}
		for port := range nodeUsed {
			used[port] = true
		}
		h.markReservedPortsOnNode(id, used)
	}
	ports := common.Ports()
	available := ports[:0]
	for _, port := range ports {
		if !used[port] {
			available = append(available, port)
		}
	}
	if len(available) == 0 {
		return 0
	}
	idx, err := rand.Int(rand.Reader, big.NewInt(int64(len(available))))
	if err != nil {
		return 0
	}
	return available[idx.Int64()]
}
