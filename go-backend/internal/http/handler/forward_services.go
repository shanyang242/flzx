package handler

import (
	"errors"
	"log"
	"net"
	"net/url"
	"strings"
	"time"

	"go-backend/internal/store/model"
)

type forwardControlAction string

const (
	forwardActionPause  forwardControlAction = "pause"
	forwardActionResume forwardControlAction = "resume"
	forwardActionDelete forwardControlAction = "delete"
)

func (h *Handler) syncForwardServices(forward *forwardRecord) error {
	_, err := h.syncForwardServicesWithWarnings(forward)
	return err
}

func (h *Handler) syncForwardServicesWithWarnings(forward *forwardRecord) ([]string, error) {
	if h == nil || forward == nil {
		return nil, errors.New("invalid forward sync context")
	}
	if _, err := h.getTunnelRecord(forward.TunnelID); err != nil {
		return nil, err
	}
	owner, err := h.repo.GetUserByID(forward.UserID)
	if err != nil {
		return nil, err
	}
	if owner != nil && owner.RoleID != 0 {
		ok, err := h.repo.UserTunnelExistsByUserAndTunnel(forward.UserID, forward.TunnelID)
		if err != nil {
			return nil, err
		}
		if !ok {
			if forward.Status == 1 && forward.PausePending == 0 {
				return nil, errors.New("转发所属用户没有该隧道的权限")
			}
			return nil, nil
		}
	}
	if forward.Status == 1 && forward.PausePending == 0 {
		if _, err := prepareForwardForRuntimeWithOwner(forward, owner, lookupForwardIPs); err != nil {
			return nil, err
		}
	}
	return h.syncRealmForward(forward, realmRenderOptions{requiredForwardID: forward.ID})
}

// applyManualForwardStatusChange persists the target manual status before
// syncing nodes so any concurrent node render/redeploy observes the new status
// inside lockKernelApply; on failure, DB state is restored before rolling back
// already-applied nodes.
func (h *Handler) applyManualForwardStatusChange(forward *forwardRecord, targetStatus int, now int64) error {
	if h == nil || forward == nil {
		return errors.New("invalid forward control context")
	}
	if !h.beginForwardSave(forward.ID) {
		return errForwardSaveBusy
	}
	defer h.finishForwardSave(forward.ID)

	cur, err := h.getForwardRecord(forward.ID)
	if err != nil {
		return err
	}
	action := forwardActionPause
	if targetStatus == 1 {
		action = forwardActionResume
		tunnel, err := h.getTunnelRecord(cur.TunnelID)
		if err != nil {
			return err
		}
		if tunnel.Status != 1 {
			return errors.New("隧道已禁用，无法恢复转发")
		}
		if _, err := h.prepareForwardForRuntime(cur); err != nil {
			return err
		}
	}
	if err := h.repo.SetManualForwardStatus(cur.UserID, cur.ID, targetStatus, now); err != nil {
		return err
	}
	appliedNodes, syncErr := h.syncRealmForwardControlNodes(cur, action, realmRenderOptions{requiredForwardID: cur.ID})
	if syncErr != nil {
		if rbErr := h.repo.RestoreForwardControlState(cur.ID, cur.Status, cur.PauseReason, cur.PausePending, cur.ResumePending, time.Now().UnixMilli()); rbErr != nil {
			log.Printf("rollback forward status failed forward=%d err=%v", cur.ID, rbErr)
		}
		if len(appliedNodes) > 0 {
			if rbErr := h.syncRealmNodesBestEffort(appliedNodes, realmRenderOptions{}); rbErr != nil {
				log.Printf("rollback partial realm control forward=%d action=%s: %v", cur.ID, action, rbErr)
			}
		}
		return syncErr
	}
	return nil
}

// deleteForwardWithControl marks the forward inactive in DB before syncing
// entry nodes so concurrent redeploys cannot re-enable a forward being deleted.
func (h *Handler) deleteForwardWithControl(forward *forwardRecord) error {
	if h == nil || forward == nil {
		return errors.New("invalid forward control context")
	}
	if !h.beginForwardSave(forward.ID) {
		return errForwardSaveBusy
	}
	defer h.finishForwardSave(forward.ID)

	cur, err := h.getForwardRecord(forward.ID)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if err := h.repo.MarkForwardPausePending(cur.ID, model.ForwardPauseReasonManual, now); err != nil {
		return err
	}
	appliedNodes, syncErr := h.syncRealmForwardControlNodes(cur, forwardActionDelete, realmRenderOptions{requiredForwardID: cur.ID})
	if syncErr != nil {
		if rbErr := h.repo.RestoreForwardControlState(cur.ID, cur.Status, cur.PauseReason, cur.PausePending, cur.ResumePending, time.Now().UnixMilli()); rbErr != nil {
			log.Printf("rollback forward delete marker failed forward=%d err=%v", cur.ID, rbErr)
		}
		if len(appliedNodes) > 0 {
			if rbErr := h.syncRealmNodesBestEffort(appliedNodes, realmRenderOptions{}); rbErr != nil {
				log.Printf("rollback partial realm delete forward=%d: %v", cur.ID, rbErr)
			}
		}
		return syncErr
	}
	if err := h.deleteForwardByID(cur.ID); err != nil {
		if rbErr := h.repo.RestoreForwardControlState(cur.ID, cur.Status, cur.PauseReason, cur.PausePending, cur.ResumePending, time.Now().UnixMilli()); rbErr != nil {
			log.Printf("rollback forward delete marker after db error failed forward=%d err=%v", cur.ID, rbErr)
		}
		if len(appliedNodes) > 0 {
			if rbErr := h.syncRealmNodesBestEffort(appliedNodes, realmRenderOptions{}); rbErr != nil {
				log.Printf("rollback partial realm delete after db error forward=%d: %v", cur.ID, rbErr)
			}
		}
		return err
	}
	return nil
}

// isNodeOfflineError returns true only when the node had no active connection
// before a command was sent (so the agent could not have executed the command).
func isNodeOfflineError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "" {
		return false
	}
	return strings.Contains(msg, "服务器不在线") || strings.Contains(msg, "节点不在线")
}

// isNodeTimeoutError returns true when a command was dispatched to an online
// node but timed out waiting for confirmation (execution outcome is unknown).
func isNodeTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	if msg == "" {
		return false
	}
	return strings.Contains(msg, "等待服务器响应超时") || strings.Contains(msg, "timeout") || strings.Contains(msg, "超时")
}

// isNodeOfflineOrTimeoutError returns true when the error indicates a node
// is unreachable (offline or timed out).
func isNodeOfflineOrTimeoutError(err error) bool {
	return isNodeOfflineError(err) || isNodeTimeoutError(err)
}

func normalizeForwardProxyProtocol(legacy, receive, send int) (int, int) {
	if send == 0 && legacy > 0 {
		send = legacy
	}
	return receive, send
}

func processServerAddress(serverAddr string) string {
	serverAddr = normalizeServerAddressInput(serverAddr)
	if serverAddr == "" {
		return serverAddr
	}
	if strings.HasPrefix(serverAddr, "[") {
		return serverAddr
	}
	// If the input is a bare IPv6 host (no port), bracket it.
	// IPv6-with-port must be provided in bracket form: [::1]:443.
	if looksLikeIPv6(serverAddr) {
		if ip := net.ParseIP(serverAddr); ip != nil && ip.To4() == nil {
			return "[" + serverAddr + "]"
		}
	}

	idx := strings.LastIndex(serverAddr, ":")
	if idx < 0 {
		if looksLikeIPv6(serverAddr) {
			return "[" + serverAddr + "]"
		}
		return serverAddr
	}
	host := strings.TrimSpace(serverAddr[:idx])
	port := strings.TrimSpace(serverAddr[idx+1:])
	if host == "" || port == "" {
		return serverAddr
	}
	if looksLikeIPv6(host) {
		return "[" + host + "]:" + port
	}
	return serverAddr
}

func normalizeServerAddressInput(serverAddr string) string {
	serverAddr = strings.TrimSpace(serverAddr)
	if serverAddr == "" {
		return serverAddr
	}

	if idx := strings.Index(serverAddr, "://"); idx > 0 {
		if parsed, err := url.Parse(serverAddr); err == nil {
			if host := strings.TrimSpace(parsed.Host); host != "" {
				return host
			}
		}
		serverAddr = serverAddr[idx+3:]
	}

	if idx := strings.IndexAny(serverAddr, "/?#"); idx >= 0 {
		serverAddr = serverAddr[:idx]
	}
	return strings.TrimSpace(serverAddr)
}

func looksLikeIPv6(address string) bool {
	return strings.Count(address, ":") >= 2
}
