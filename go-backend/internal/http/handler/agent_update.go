package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/ws"
)

type nodeAgentReport struct {
	ID int64 `json:"id"`
	ws.AgentUpdateStatus
}

type agentReleaseStatus struct {
	TargetTag     string            `json:"targetTag"`
	TargetVersion string            `json:"targetVersion"`
	ManualCommand string            `json:"manualCommand"`
	Reason        string            `json:"reason,omitempty"`
	Nodes         []nodeAgentReport `json:"nodes"`
}

type agentUpdateRequest struct {
	ID            int64  `json:"id"`
	Action        string `json:"action"`
	TargetVersion string `json:"targetVersion"`
}

var (
	stableAgentVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.(0|[1-9][0-9]{0,8})){2}$`)
	agentJobID         = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

func newerAgentVersion(target, current string) bool {
	if !stableAgentVersion.MatchString(target) || !stableAgentVersion.MatchString(current) {
		return false
	}
	a, b := strings.Split(target, "."), strings.Split(current, ".")
	for i := range a {
		if a[i] != b[i] {
			next, _ := strconv.Atoi(a[i])
			prev, _ := strconv.Atoi(b[i])
			return next > prev
		}
	}
	return false
}

// Local development builds can still install "latest", but online updates
// require a specific stable release and an independently pinned digest.
func pinnedAgentTarget() (tag, version, digest string, err error) {
	tag, digest, err = agentRelease()
	if err != nil {
		return "", "", "", err
	}
	version = strings.TrimPrefix(tag, "agent-")
	if !stableAgentVersion.MatchString(version) || digest == "" {
		return "", "", "", errors.New("请在主控固定 Agent 稳定版和安装脚本校验值")
	}
	return tag, version, digest, nil
}

func (h *Handler) nodeAgentStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !isAdminRequest(r) {
		response.WriteJSON(w, response.Err(403, "仅管理员可查看 Agent 升级状态"))
		return
	}
	nodes, err := h.repo.ListNodeVersions()
	if err != nil {
		response.WriteJSON(w, response.ErrInternal())
		return
	}
	tag, version, digest, err := pinnedAgentTarget()
	out := agentReleaseStatus{TargetTag: tag, TargetVersion: version, Nodes: make([]nodeAgentReport, 0, len(nodes))}
	if err != nil {
		out.Reason = err.Error()
	} else {
		// Never regenerate the node secret. Use a private directory, including
		// on machines where /tmp is mounted noexec.
		out.ManualCommand = `(set -eu; d=$(mktemp -d); trap 'rm -f "$d/install.sh"; rmdir "$d"' EXIT; cd "$d"; ` +
			downloadAgentInstaller(tag, digest) + " && FLZX_KEEP_CONFIG=1 sh ./install.sh)"
	}
	for _, n := range nodes {
		status, online := h.wsServer.AgentStatus(n.ID)
		if !online {
			status = ws.LegacyAgentStatus(n.Version.String)
		}
		out.Nodes = append(out.Nodes, nodeAgentReport{ID: n.ID, AgentUpdateStatus: status})
	}
	response.WriteJSON(w, response.OK(out))
}

// Reject concurrent clicks and renders rather than queueing an operation
// against a different running version. The updater owns the long-lived lock.
func (h *Handler) tryAgentLock(id int64) func() {
	l := h.retainNodeLock(id)
	if !l.entry.mu.TryLock() {
		l.Release()
		return nil
	}
	l.locked = true
	if !l.entry.applyMu.TryLock() {
		l.Release()
		return nil
	}
	return func() {
		l.entry.applyMu.Unlock()
		l.Release()
	}
}

func (h *Handler) nodeAgentUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !isAdminRequest(r) {
		response.WriteJSON(w, response.Err(403, "仅管理员可升级 Agent"))
		return
	}
	var req agentUpdateRequest
	if decodeJSONWithLimit(r.Body, &req, 4096) != nil || req.ID <= 0 ||
		(req.Action != "upgrade" && req.Action != "rollback") || !stableAgentVersion.MatchString(req.TargetVersion) {
		response.WriteJSON(w, response.ErrDefault("请检查服务器、操作和目标版本"))
		return
	}
	unlock := h.tryAgentLock(req.ID)
	if unlock == nil {
		response.WriteJSON(w, response.Err(409, "服务器正在处理其他操作，请稍后再试"))
		return
	}
	defer unlock()
	status, err := h.startAgentUpdate(r.Context(), req)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(nodeAgentReport{ID: req.ID, AgentUpdateStatus: status}))
}

func (h *Handler) startAgentUpdate(ctx context.Context, req agentUpdateRequest) (ws.AgentUpdateStatus, error) {
	var empty ws.AgentUpdateStatus
	report, online := h.wsServer.AgentStatus(req.ID)
	if !online {
		return empty, errors.New("服务器不在线")
	}
	if !report.Supported || report.Mode != "script" {
		return empty, errors.New("仅支持已启用在线升级的脚本安装节点")
	}
	// The administrator can only confirm the panel's configured release or
	// the updater's local backup. The browser cannot supply a URL or digest.
	tag, digest := "", ""
	if req.Action == "upgrade" {
		var version string
		var err error
		tag, version, digest, err = pinnedAgentTarget()
		if err != nil {
			return empty, err
		}
		if req.TargetVersion != version || !newerAgentVersion(version, report.Version) {
			return empty, errors.New("目标版本已变化或不高于当前版本，请刷新")
		}
	}
	current, err := h.agentCommand(ctx, req.ID, "AgentUpdateStatus", nil)
	if err != nil || current.Version != report.Version {
		return empty, errors.New("无法确认当前 Agent 状态，请刷新后重试")
	}
	switch current.Phase {
	case "idle", "failed", "rolled_back", "succeeded":
	default:
		return empty, errors.New("Agent 正在处理其他升级任务")
	}
	if req.Action == "rollback" {
		if req.TargetVersion != current.PreviousVersion || !newerAgentVersion(current.Version, req.TargetVersion) {
			return empty, errors.New("回退版本不可用或已变化，请刷新")
		}
		tag = current.PreviousVersion
	}
	if !h.agentHealthy(ctx, req.ID) {
		return empty, errors.New("暂不能确认服务器的转发和计量状态，请等配置和计量回执同步后重试")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return empty, errors.New("无法创建升级任务")
	}
	job := hex.EncodeToString(nonce[:])
	status, err := h.agentCommand(ctx, req.ID, "AgentUpdate", map[string]string{
		"action": req.Action, "tag": tag, "installerSHA256": digest, "jobId": job,
	})
	if err != nil || status.JobID != job || status.TargetVersion != req.TargetVersion {
		return empty, errors.New("未收到有效的升级回执，请先刷新状态，避免重复操作")
	}
	return status, nil
}

func (h *Handler) agentCommand(ctx context.Context, id int64, cmd string, body map[string]string) (ws.AgentUpdateStatus, error) {
	if body == nil {
		body = map[string]string{}
	}
	result, err := h.sendNodeCommandWithContext(ctx, id, cmd, body, 5*time.Second, false)
	status := result.AgentUpdate
	if err != nil || result.Type != cmd+"Response" || status == nil || status.Mode != "script" || !status.Supported ||
		!stableAgentVersion.MatchString(status.Version) {
		return ws.AgentUpdateStatus{}, errors.New("Agent 未返回有效状态")
	}
	return *status, nil
}
