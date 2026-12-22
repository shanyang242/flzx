package handler

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/store/repo"
)

var errForwardSaveBusy = errors.New("该转发正在保存，请稍后重试")

// Only an authorized editor may observe or claim the save marker. Re-read
// the rule after claiming it in case another save completed in between.
func (h *Handler) beginForwardEdit(actorID int64, role int, id int64) (*forwardRecord, error) {
	if _, err := h.ensureForwardAccessByActor(actorID, role, id); err != nil {
		return nil, err
	}
	if !h.beginForwardSave(id) {
		return nil, errForwardSaveBusy
	}
	f, err := h.ensureForwardAccessByActor(actorID, role, id)
	if err != nil {
		h.finishForwardSave(id)
		return nil, err
	}
	return f, nil
}

func (h *Handler) forwardUpdate(w http.ResponseWriter, r *http.Request) {
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	id := asInt64(req["id"], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("转发ID不能为空"))
		return
	}
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
		return
	}
	forward, err := h.beginForwardEdit(actorUserID, actorRole, id)
	if err != nil {
		switch {
		case errors.Is(err, errForwardNotFound):
			response.WriteJSON(w, response.ErrDefault("转发不存在"))
		case errors.Is(err, errForwardSaveBusy):
			response.WriteJSON(w, response.ErrDefault(err.Error()))
		default:
			response.WriteJSON(w, response.Err(-2, err.Error()))
		}
		return
	}
	defer h.finishForwardSave(id)

	oldPorts, err := h.listForwardPorts(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}

	tunnelID := asInt64(req["tunnelId"], forward.TunnelID)
	if tunnelID <= 0 {
		response.WriteJSON(w, response.ErrDefault("隧道ID不能为空"))
		return
	}
	if tunnelID != forward.TunnelID {
		if actorRole != 0 {
			if err := h.checkUserForwardActionAllowed(actorUserID, actorRole, tunnelID, "迁移"); err != nil {
				response.WriteJSON(w, response.ErrDefault(err.Error()))
				return
			}
		}
		if err := h.checkForwardMigrationOwner(h.repo, forward, tunnelID, 0); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
	} else if err := h.checkUserForwardActionAllowed(actorUserID, actorRole, tunnelID, "更新"); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	tunnel, err := h.getTunnelRecord(tunnelID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
		return
	}
	if tunnel.Status != 1 {
		response.WriteJSON(w, response.ErrDefault("隧道已禁用，无法更新转发"))
		return
	}

	name := strings.TrimSpace(asString(req["name"]))
	if name == "" {
		name = forward.Name
	}
	if err := validateForwardName(name); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	remoteAddr := strings.TrimSpace(asString(req["remoteAddr"]))
	if remoteAddr == "" {
		remoteAddr = forward.RemoteAddr
	}
	if err := validateForwardRemoteAddrBounds(remoteAddr); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	if _, err := h.prepareForwardForRuntime(&forwardRecord{UserID: forward.UserID, RemoteAddr: remoteAddr}); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	strategy, err := normalizeForwardStrategy(asString(req["strategy"]), forward.Strategy)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	hasInIP := false
	inIp := ""
	if rawInIP, ok := req["inIp"]; ok {
		hasInIP = true
		inIp = strings.TrimSpace(asString(rawInIP))
		if err := validateListenIP(inIp); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		if actorRole != 0 {
			var current []forwardPortRecord
			if tunnelID == forward.TunnelID {
				current = oldPorts
			}
			if err := h.validateUserListenIP(tunnelID, inIp, current); err != nil {
				response.WriteJSON(w, response.ErrDefault(err.Error()))
				return
			}
		}
	}
	fwdEntryNodes, err := h.tunnelEntryNodeIDs(tunnelID)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if hasInIP && strings.TrimSpace(inIp) != "" && len(fwdEntryNodes) > 1 {
		response.WriteJSON(w, response.ErrDefault("多入口隧道的转发不支持自定义监听IP"))
		return
	}
	// When switching tunnels, entry nodes / service base may change. We must clean up old
	// listeners on nodes that will be removed, otherwise the old ports keep listening.
	tunnelChanged := tunnelID != forward.TunnelID
	oldNodeIDs := forwardPortNodeIDs(oldPorts)
	newNodeIDs := uniqueInt64s(fwdEntryNodes)
	var removedNodeIDs []int64
	var keptNodeIDs []int64
	if tunnelChanged {
		removedNodeIDs = diffInt64s(oldNodeIDs, newNodeIDs)
		keptNodeIDs = diffInt64s(oldNodeIDs, removedNodeIDs)
	}
	requestedPort, err := parseForwardPort(req["inPort"])
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	_, inPortProvided := req["inPort"]
	proxyProtocol, err := parseProxyProtocolVersion(req["proxyProtocol"], forward.ProxyProtocol)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocolReceive, err := parseProxyProtocolVersion(req["proxyProtocolReceive"], forward.ProxyProtocolReceive)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	proxyProtocolSend, err := parseProxyProtocolVersion(req["proxyProtocolSend"], forward.ProxyProtocolSend)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	var (
		validation   error
		updateErr    error
		slotReserved bool
		portResToken uint64
	)
	defer func() {
		if portResToken != 0 {
			h.releaseForwardPorts(portResToken)
		}
		if slotReserved {
			h.releaseTunnelSlot(forward.UserID, forward.TunnelID)
		}
	}()
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()

		// A tunnel may have a different port on each entry. Only an explicit
		// port change or a migration requests one common port.
		preservePorts := !tunnelChanged && requestedPort <= 0 && len(oldPorts) > 0
		port := requestedPort
		if !preservePorts {
			if port <= 0 {
				if !inPortProvided {
					port = pickForwardPortFromRecords(oldPorts)
				}
				if port <= 0 {
					port = h.pickTunnelPort(tunnelID)
				}
			}
			if port <= 0 {
				validation = errors.New("入口服务器没有共同的可用端口")
				return
			}
			if err := h.validateForwardPortOnEntryNodes(fwdEntryNodes, port, id); err != nil {
				validation = err
				return
			}
		}
		var entries []forwardPortReplaceEntry
		switch {
		case preservePorts && hasInIP:
			for _, fp := range oldPorts {
				entries = append(entries, forwardPortReplaceEntry{NodeID: fp.NodeID, Port: fp.Port, InIP: inIp})
			}
		case !preservePorts && (hasInIP || tunnelChanged):
			entries = forwardPortEntries(fwdEntryNodes, port, inIp)
		case !preservePorts:
			entries = buildForwardPortEntriesWithPreservedInIP(fwdEntryNodes, oldPorts, port)
		}
		if entries != nil {
			portResToken = h.reserveForwardPorts(forward.ID, oldPorts)
		}
		updateErr = h.saveForwardChange(forward, tunnelID, entries, func(tx *repo.Repository) error {
			return tx.UpdateForward(id, name, tunnelID, remoteAddr, strategy, time.Now().UnixMilli(), proxyProtocol, proxyProtocolReceive, proxyProtocolSend)
		})
		if updateErr != nil {
			if portResToken != 0 {
				h.releaseForwardPorts(portResToken)
				portResToken = 0
			}
			return
		}
		if tunnelChanged {
			h.reserveTunnelSlot(forward.UserID, forward.TunnelID)
			slotReserved = true
		}
	}()
	if validation != nil {
		response.WriteJSON(w, response.ErrDefault(validation.Error()))
		return
	}
	if updateErr != nil {
		if errors.Is(updateErr, repo.ErrForwardPortConflict) {
			response.WriteJSON(w, response.ErrDefault(updateErr.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, updateErr.Error()))
		return
	}
	warnings, err := h.deployForwardChange(forward, oldPorts, keptNodeIDs, removedNodeIDs)
	if err != nil {
		if rbErr := h.rollbackForwardMutationWithRelease(forward, oldPorts, &slotReserved, &portResToken); rbErr != nil {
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

type forwardPortReplaceEntry = struct {
	NodeID int64
	Port   int
	InIP   string
}

func buildForwardPortEntriesWithPreservedInIP(entryNodeIDs []int64, oldPorts []forwardPortRecord, port int) []forwardPortReplaceEntry {
	preservedByNode := make(map[int64]string)
	for _, fp := range oldPorts {
		current, exists := preservedByNode[fp.NodeID]
		if !exists {
			preservedByNode[fp.NodeID] = fp.InIP
			continue
		}
		if strings.TrimSpace(current) == "" && strings.TrimSpace(fp.InIP) != "" {
			preservedByNode[fp.NodeID] = fp.InIP
		}
	}

	entries := make([]forwardPortReplaceEntry, 0, len(entryNodeIDs))
	for _, nid := range entryNodeIDs {
		entries = append(entries, forwardPortReplaceEntry{
			NodeID: nid,
			Port:   port,
			InIP:   preservedByNode[nid],
		})
	}

	return entries
}

func forwardPortEntries(nodeIDs []int64, port int, inIP string) []forwardPortReplaceEntry {
	entries := make([]forwardPortReplaceEntry, len(nodeIDs))
	for i, id := range nodeIDs {
		entries[i] = forwardPortReplaceEntry{NodeID: id, Port: port, InIP: inIP}
	}
	return entries
}

// The caller holds forwardPortMu. A migration must never publish the new
// tunnel without a durable record of the old runtime and its ports.
func (h *Handler) saveForwardChange(old *forwardRecord, target int64, entries []forwardPortReplaceEntry, update func(*repo.Repository) error) error {
	if old.TunnelID != target {
		h.forwardCleanupMu.Lock()
		defer h.forwardCleanupMu.Unlock()
	}
	return h.repo.Transaction(func(tx *repo.Repository) error {
		if old.TunnelID != target {
			current, err := tx.GetForwardRecord(old.ID)
			if err != nil {
				return err
			}
			if current == nil || current.TunnelID != old.TunnelID || current.UserID != old.UserID {
				return errors.New("转发已变更，请刷新后重试")
			}
			if err := h.checkForwardMigrationOwner(tx, old, target, 0); err != nil {
				return err
			}
			if err := tx.QueueForwardMigration(old); err != nil {
				return err
			}
		}
		if update != nil {
			if err := update(tx); err != nil {
				return err
			}
		} else if err := tx.UpdateForwardTunnel(old.ID, target, time.Now().UnixMilli()); err != nil {
			return err
		}
		if entries != nil {
			return tx.ReplaceForwardPorts(old.ID, entries)
		}
		return nil
	})
}

func (h *Handler) migrateForward(id, actorID int64, role int, target int64) ([]string, error) {
	f, err := h.beginForwardEdit(actorID, role, id)
	if err != nil {
		return nil, err
	}
	defer h.finishForwardSave(id)
	if f.TunnelID == target {
		return nil, errors.New("规则已在目标隧道中")
	}
	nodes, err := h.tunnelEntryNodeIDs(target)
	if err != nil {
		return nil, err
	}
	ports, err := h.listForwardPorts(id)
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 {
		return nil, errors.New("转发入口端口不存在")
	}
	var portResToken uint64
	err = func() error {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		port := pickForwardPortFromRecords(ports)
		if port <= 0 {
			port = h.pickTunnelPort(target)
		}
		if port <= 0 {
			return errors.New("入口服务器没有共同的可用端口")
		}
		if err := h.validateForwardPortOnEntryNodes(nodes, port, id); err != nil {
			return err
		}
		portResToken = h.reserveForwardPorts(f.ID, ports)
		if err := h.saveForwardChange(f, target, forwardPortEntries(nodes, port, ""), nil); err != nil {
			if portResToken != 0 {
				h.releaseForwardPorts(portResToken)
				portResToken = 0
			}
			return err
		}
		h.reserveTunnelSlot(f.UserID, f.TunnelID)
		return nil
	}()
	if err != nil {
		return nil, err
	}
	reserved := true
	defer func() {
		if portResToken != 0 {
			h.releaseForwardPorts(portResToken)
		}
		if reserved {
			h.releaseTunnelSlot(f.UserID, f.TunnelID)
		}
	}()
	oldNodes := forwardPortNodeIDs(ports)
	removed := diffInt64s(oldNodes, nodes)
	warnings, err := h.deployForwardChange(f, ports, diffInt64s(oldNodes, removed), removed)
	if err != nil {
		if rbErr := h.rollbackForwardMutationWithRelease(f, ports, &reserved, &portResToken); rbErr != nil {
			return nil, fmt.Errorf("%w（回滚失败：%v）", err, rbErr)
		}
	}
	return warnings, err
}

func (h *Handler) deployForwardChange(old *forwardRecord, oldPorts []forwardPortRecord, kept, removed []int64) ([]string, error) {
	updated, err := h.getForwardRecord(old.ID)
	if err != nil {
		return nil, err
	}
	// Snapshot any pending cleanup IDs on kept nodes before syncing realm so
	// we can acknowledge them once the full node render succeeds without
	// clearing rows queued concurrently during the RPC.
	keptLastID := make(map[int64]int64, len(kept))
	for _, id := range kept {
		if rows, err := h.repo.PendingForwardCleanups(id); err == nil && len(rows) > 0 {
			keptLastID[id] = rows[len(rows)-1].ID
		}
	}
	syncWarnings, err := h.syncForwardServicesWithWarnings(updated)
	if err != nil {
		return nil, err
	}
	warnings := append([]string(nil), syncWarnings...)
	if len(syncWarnings) == 0 {
		for id, lastID := range keptLastID {
			_ = h.repo.FinishForwardCleanups(id, lastID)
		}
	}
	for _, id := range removed {
		if err := h.flushForwardCleanups(id); err != nil {
			warnings = append(warnings, fmt.Sprintf("服务器 %s 旧监听等待清理，稍后重试。%v", h.nodeLabel(id), err))
		}
	}
	return warnings, nil
}

func (h *Handler) rollbackForwardMutation(oldForward *forwardRecord, oldPorts []forwardPortRecord) error {
	return h.rollbackForwardMutationWithRelease(oldForward, oldPorts, nil, nil)
}

func (h *Handler) rollbackForwardMutationWithRelease(oldForward *forwardRecord, oldPorts []forwardPortRecord, slotReserved *bool, portResToken *uint64) error {
	if h == nil || oldForward == nil || h.repo == nil {
		if h != nil {
			if portResToken != nil && *portResToken != 0 {
				h.releaseForwardPorts(*portResToken)
				*portResToken = 0
			}
			if oldForward != nil {
				if slotReserved != nil && *slotReserved {
					h.releaseTunnelSlot(oldForward.UserID, oldForward.TunnelID)
					*slotReserved = false
				}
			}
		}
		return nil
	}

	var cleanupNodes []int64
	var portsErr error
	func() {
		h.forwardPortMu.Lock()
		defer h.forwardPortMu.Unlock()
		defer func() {
			if portResToken != nil && *portResToken != 0 {
				h.releaseForwardPorts(*portResToken)
				*portResToken = 0
			}
			if slotReserved != nil && *slotReserved {
				h.releaseTunnelSlot(oldForward.UserID, oldForward.TunnelID)
				*slotReserved = false
			}
		}()
		h.forwardCleanupMu.Lock()
		defer h.forwardCleanupMu.Unlock()
		portsErr = h.repo.Transaction(func(tx *repo.Repository) error {
			current, err := tx.GetForwardRecord(oldForward.ID)
			if err != nil {
				return err
			}
			if current == nil {
				return errForwardNotFound
			}
			for _, fp := range oldPorts {
				if fp.NodeID <= 0 || fp.Port <= 0 {
					continue
				}
				occupied, err := tx.HasOtherForwardOnNodePort(fp.NodeID, fp.Port, oldForward.ID)
				if err != nil {
					return err
				}
				if occupied || h.isForwardPortReservedByOther(fp.NodeID, fp.Port, oldForward.ID) {
					return fmt.Errorf("%w: %s 端口 %d 已被其他转发占用", repo.ErrForwardPortConflict, nodeLabelWithRepo(tx, fp.NodeID), fp.Port)
				}
			}
			if current.TunnelID != oldForward.TunnelID {
				if err := tx.QueueForwardMigration(current); err != nil {
					return err
				}
				ports, err := tx.ListForwardPorts(oldForward.ID)
				if err != nil {
					return err
				}
				cleanupNodes = forwardPortNodeIDs(ports)
			}
			userName := oldForward.UserName
			if strings.TrimSpace(current.UserName) != "" {
				userName = current.UserName
			}
			if err := tx.RollbackForwardFields(
				oldForward.ID, oldForward.UserID, userName, oldForward.Name,
				oldForward.TunnelID, oldForward.RemoteAddr, oldForward.Strategy, current.Status,
				oldForward.ProxyProtocol, oldForward.ProxyProtocolReceive, oldForward.ProxyProtocolSend,
				time.Now().UnixMilli(),
			); err != nil {
				return err
			}
			entries := make([]forwardPortReplaceEntry, len(oldPorts))
			for i, fp := range oldPorts {
				entries[i] = forwardPortReplaceEntry{NodeID: fp.NodeID, Port: fp.Port, InIP: fp.InIP}
			}
			return tx.ReplaceForwardPorts(oldForward.ID, entries)
		})
	}()

	if portsErr != nil {
		log.Printf("rollback forward %d: %v", oldForward.ID, portsErr)
		return portsErr
	}
	for _, id := range cleanupNodes {
		h.cleanupNodeForwards(id)
	}
	if restored, err := h.getForwardRecord(oldForward.ID); err == nil {
		ports, pErr := h.listForwardPorts(restored.ID)
		if pErr == nil {
			if err := h.syncRealmNodesBestEffort(forwardPortNodeIDs(ports), realmRenderOptions{}); err != nil {
				log.Printf("restore forward %d: %v", restored.ID, err)
			}
		}
	}
	return nil
}
