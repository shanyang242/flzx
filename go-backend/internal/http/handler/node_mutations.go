package handler

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/kernel"
	"go-backend/internal/portrange"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

var errNodeDeleteBusy = errors.New("该服务器存在正在保存或迁移中的转发规则，请稍后重试")

func (h *Handler) nodeCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSONNumbers(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	name := asString(req["name"])
	serverIP := asString(req["serverIp"])
	if name == "" || serverIP == "" {
		response.WriteJSON(w, response.ErrDefault("服务器名称和地址不能为空"))
		return
	}
	if err := IsValidNodeAddress(serverIP); err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	portSpec := defaultString(asString(req["port"]), "1000-65535")
	if len(portrange.Parse(portSpec)) == 0 {
		response.WriteJSON(w, response.ErrDefault("端口格式错误，应为 1-65535 范围内的端口或区间"))
		return
	}
	expiryTime, err := parseOptionalExpiryTime(req, sql.NullInt64{})
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}

	now := time.Now().UnixMilli()
	inx := h.repo.NextIndex("node")
	status := 0
	if err := h.repo.CreateNode(
		name,
		randomToken(16),
		serverIP,
		nullableText(asString(req["serverIpV4"])),
		nullableText(asString(req["serverIpV6"])),
		portSpec,
		nullableText(asString(req["interfaceName"])),
		nullableText(""),
		nullableText(strings.TrimSpace(asString(req["remark"]))),
		expiryTime,
		nullableText(normalizeNodeRenewalCycle(asString(req["renewalCycle"]))),
		now,
		status,
		defaultString(asString(req["tcpListenAddr"]), "[::]"),
		defaultString(asString(req["udpListenAddr"]), "[::]"),
		inx,
		nullableText(asString(req["extraIPs"])),
	); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) nodeUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSONNumbers(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	id := asInt64(req["id"], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("服务器ID不能为空"))
		return
	}

	oldNode, err := h.repo.GetNodeByID(id)
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if oldNode == nil {
		response.WriteJSON(w, response.ErrDefault("服务器不存在"))
		return
	}

	serverIP := asString(req["serverIp"])
	if serverIP != "" {
		if err := IsValidNodeAddress(serverIP); err != nil {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
	}
	portSpec := defaultString(asString(req["port"]), "1000-65535")
	if len(portrange.Parse(portSpec)) == 0 {
		response.WriteJSON(w, response.ErrDefault("端口格式错误，应为 1-65535 范围内的端口或区间"))
		return
	}
	expiryTime, err := parseOptionalExpiryTime(req, oldNode.ExpiryTime)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	tcpListenAddr := defaultString(asString(req["tcpListenAddr"]), "[::]")
	udpListenAddr := defaultString(asString(req["udpListenAddr"]), "[::]")
	interfaceName := strings.TrimSpace(asString(req["interfaceName"]))

	oldTCP := strings.TrimSpace(oldNode.TCPListenAddr)
	if oldTCP == "" {
		oldTCP = "[::]"
	}
	oldUDP := strings.TrimSpace(oldNode.UDPListenAddr)
	if oldUDP == "" {
		oldUDP = "[::]"
	}
	oldIface := ""
	if oldNode.InterfaceName.Valid {
		oldIface = strings.TrimSpace(oldNode.InterfaceName.String)
	}
	needRealmSync := oldTCP != tcpListenAddr || oldUDP != udpListenAddr || oldIface != interfaceName
	if !needRealmSync {
		if k, kErr := h.repo.GetNodeKernelByType(id, kernel.TypeRealm); kErr == nil && k != nil {
			if k.Status == kernelStatusError || k.Status == kernelStatusPending || k.AppliedHash != k.ConfigHash {
				needRealmSync = true
			}
		}
	}

	now := time.Now().UnixMilli()
	if err := h.repo.UpdateNode(id,
		asString(req["name"]),
		serverIP,
		nullableText(asString(req["serverIpV4"])),
		nullableText(asString(req["serverIpV6"])),
		portSpec,
		nullableText(interfaceName),
		nullableText(asString(req["extraIPs"])),
		nullableText(strings.TrimSpace(asString(req["remark"]))),
		expiryTime,
		nullableText(normalizeNodeRenewalCycle(asString(req["renewalCycle"]))),
		tcpListenAddr,
		udpListenAddr,
		now,
	); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	if needRealmSync {
		warnings, syncErr := h.syncRealmNodes([]int64{id}, realmRenderOptions{})
		if syncErr != nil {
			if rbErr := h.repo.RestoreNode(oldNode); rbErr != nil {
				log.Printf("rollback node update failed node_id=%d err=%v", id, rbErr)
				response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("%v（数据库回滚失败：%v）", syncErr, rbErr)))
				return
			}
			if isNodeTimeoutError(syncErr) {
				if rbSyncErr := h.syncRealmNodesBestEffort([]int64{id}, realmRenderOptions{}); rbSyncErr != nil {
					log.Printf("rollback node update realm sync failed node_id=%d err=%v", id, rbSyncErr)
				}
			}
			response.WriteJSON(w, response.ErrDefault(syncErr.Error()))
			return
		}
		if len(warnings) > 0 {
			response.WriteJSON(w, response.OK(map[string]interface{}{"warnings": warnings}))
			return
		}
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) nodeDelete(w http.ResponseWriter, r *http.Request) {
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
		response.WriteJSON(w, response.ErrDefault("id不能为空"))
		return
	}
	// Without the flag (older API clients) only the panel record is removed.
	result, err := h.deleteNode(id, asBool(req["uninstall"], false))
	if err != nil {
		if errors.Is(err, repo.ErrNodeDeleteBlocked) || errors.Is(err, errNodeDeleteBusy) {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(result))
}

func (h *Handler) nodeInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}

	var req struct {
		ID         int64  `json:"id"`
		Channel    string `json:"channel"`
		Mode       string `json:"mode"`
		Privileged bool   `json:"privileged"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("参数错误"))
		return
	}

	secret, err := h.repo.GetNodeSecret(req.ID)
	if err != nil {
		response.WriteJSON(w, response.ErrDefault("服务器不存在"))
		return
	}
	panelAddr, err := h.repo.GetViteConfigValue("ip")
	if err != nil {
		if err == sql.ErrNoRows {
			response.WriteJSON(w, response.ErrDefault("请先在设置 → 基本中填写并保存面板后端地址（IP:端口或域名:端口），再生成安装命令"))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	address, addressErr := panelAgentAddress(panelAddr)
	if addressErr != nil {
		response.WriteJSON(w, response.ErrDefault(addressErr.Error()))
		return
	}
	if address == "" {
		response.WriteJSON(w, response.ErrDefault("请先在设置 → 基本中填写并保存面板后端地址（https://域名 或 域名:端口），再生成安装命令"))
		return
	}

	version := installReleaseVersion()
	scriptURL := fmt.Sprintf("https://github.com/%s/releases/latest/download/install.sh", githubRepo)
	if version != "latest" {
		scriptURL = fmt.Sprintf("https://github.com/%s/releases/download/%s/install.sh", githubRepo, version)
	}

	// Keep the verified release origin independent of user-provided arguments.
	const httpsOnly = " --proto '=https' --proto-redir '=https'"
	cmd := "curl -fsSL " + scriptURL + " -o ./install.sh" + httpsOnly
	if expectedSHA := trustedInstallScriptSHA256(); expectedSHA != "" {
		cmd += fmt.Sprintf(" && printf '%%s  ./install.sh\\n' '%s' | sha256sum -c -", expectedSHA)
	} else {
		cmd += " && curl -fsSL " + scriptURL + ".sha256 -o ./install.sh.sha256" + httpsOnly + " && sha256sum -c ./install.sh.sha256 && rm -f ./install.sh.sha256"
	}
	cmd += " && chmod +x ./install.sh && ./install.sh -a " + shellQuote(address) + " -s " + shellQuote(secret)
	switch strings.ToLower(strings.TrimSpace(req.Mode)) {
	case "docker":
		response.WriteJSON(w, response.OK(dockerInstallCommand(version, address, secret, req.Privileged)))
	case "docker-compose":
		response.WriteJSON(w, response.OK(dockerComposeInstallCommand(version, address, secret, req.Privileged)))
	case "all":
		response.WriteJSON(w, response.OK(nodeInstallCommands{
			Script:                  cmd,
			Docker:                  dockerInstallCommand(version, address, secret, false),
			DockerPrivileged:        dockerInstallCommand(version, address, secret, true),
			DockerCompose:           dockerComposeInstallCommand(version, address, secret, false),
			DockerComposePrivileged: dockerComposeInstallCommand(version, address, secret, true),
		}))
	default:
		response.WriteJSON(w, response.OK(cmd))
	}
}

func installReleaseVersion() string {
	if v := strings.TrimSpace(pinnedReleaseVersion); v != "" {
		return v
	}
	return "latest"
}

func isValidSHA256Hex(v string) bool {
	if len(v) != 64 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func trustedInstallScriptSHA256() string {
	if env := strings.ToLower(strings.TrimSpace(os.Getenv("FLZX_INSTALL_SCRIPT_SHA256"))); isValidSHA256Hex(env) {
		return env
	}
	if pinned := strings.ToLower(strings.TrimSpace(pinnedInstallScriptSHA256)); isValidSHA256Hex(pinned) {
		return pinned
	}
	return ""
}

var panelHostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// panelAgentAddress enforces TLS-only panel addresses for agent installs.
// Bare host[:port] values default to https://; cleartext http:// and ws:// are rejected.
func panelAgentAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if ip, err := netip.ParseAddr(raw); err == nil && ip.Is6() && ip.Zone() == "" {
		return "https://[" + ip.String() + "]", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	invalid := errors.New("面板后端地址无效，请检查域名、IPv6 括号和端口")
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(raw, " \t\n\r") {
		return "", invalid
	}
	switch u.Scheme {
	case "https", "wss":
	case "http", "ws":
		return "", errors.New("面板后端地址仅支持 HTTPS/WSS 加密连接，禁止使用明文 HTTP/WS")
	default:
		return "", errors.New("不支持的面板地址协议，仅支持 HTTPS/WSS")
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" || !strings.HasPrefix(u.Host, "[") {
			return "", invalid
		}
	} else {
		if len(host) > 254 {
			return "", invalid
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if !panelHostLabel.MatchString(label) {
				return "", invalid
			}
		}
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return "", invalid
		}
	}
	return "https://" + u.Host, nil
}

type nodeInstallCommands struct {
	Script                  string `json:"script"`
	Docker                  string `json:"docker"`
	DockerPrivileged        string `json:"dockerPrivileged"`
	DockerCompose           string `json:"dockerCompose"`
	DockerComposePrivileged string `json:"dockerComposePrivileged"`
}

// dockerInstallCommand runs the agent image published with the release.
// Host networking lets forwards listen on any port, NET_ADMIN is for the
// nftables counters and whitelists, and the restart policy brings the
// container back after a one-click upgrade. An existing container of the
// same name is replaced, so the command also reinstalls.
func dockerInstallCommand(version, panelAddr, secret string, privileged bool) string {
	owner := strings.ToLower(strings.SplitN(githubRepo, "/", 2)[0])
	privilegedFlag := ""
	if privileged {
		privilegedFlag = " --privileged"
	}
	script := fmt.Sprintf(`set -eu
name=flzx-agent
data=/etc/flzx-agent
destination=/etc/flzx-agent
current=$(docker inspect -f '{{.Name}}' flzx-agent 2>/dev/null || true)
if [ -n "$current" ]; then
  data=$(docker inspect -f '{{range .Mounts}}{{if eq .Destination "/etc/flzx-agent"}}{{if eq .Type "volume"}}{{.Name}}{{else}}{{.Source}}{{end}}{{println}}{{end}}{{end}}' "$name")
  case "$data" in ''|*'
'*) echo '无法唯一识别节点数据挂载，重装已停止' >&2; exit 1;; esac
fi
image=%s
docker pull "$image"
if [ -n "$current" ]; then docker rm -f "$name"; fi
# Re-arm only this explicit installation, never an automatic restart.
docker run --rm -v "$data:$destination" --entrypoint /bin/sh "$image" -c 'rm -f /etc/flzx-agent/.uninstalled'
docker run -d --name "$name" --restart unless-stopped --network host --cap-add NET_ADMIN%s \
  -v "$data:$destination" -e FLZX_AGENT_DATA_DIR="$destination" \
  -e FLZX_AGENT_ADDR=%s -e FLZX_AGENT_SECRET=%s "$image"`,
		shellQuote("ghcr.io/"+owner+"/flzx-agent:"+version), privilegedFlag, shellQuote(panelAddr), shellQuote(secret))
	return "sh -c " + shellQuote(script)
}

// dockerComposeInstallCommand keeps the compose file under a stable directory
// so reinstalling and changing the privileged switch only rewrites one file.
func dockerComposeInstallCommand(version, panelAddr, secret string, privileged bool) string {
	owner := strings.ToLower(strings.SplitN(githubRepo, "/", 2)[0])
	privilegedLine := ""
	if privileged {
		privilegedLine = "    privileged: true\n"
	}
	// Compose interpolates "$" in values; doubling it keeps the secret intact.
	value := func(v string) string { return strconv.Quote(strings.ReplaceAll(v, "$", "$$")) }
	return fmt.Sprintf(`(
set -eu
mkdir -p /opt/docker/flzx-agent
# The file holds the node secret: create it unreadable to other users.
(umask 077 && cat > /opt/docker/flzx-agent/docker-compose.yaml.new) <<'EOF'
services:
  flzx-agent:
    image: ghcr.io/%s/flzx-agent:%s
    container_name: flzx-agent
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_ADMIN
%s    volumes:
      - /etc/flzx-agent:/etc/flzx-agent
    environment:
      FLZX_AGENT_DATA_DIR: "/etc/flzx-agent"
      FLZX_AGENT_ADDR: %s
      FLZX_AGENT_SECRET: %s
EOF
chmod 600 /opt/docker/flzx-agent/docker-compose.yaml.new
docker compose -f /opt/docker/flzx-agent/docker-compose.yaml.new pull
mv -f /opt/docker/flzx-agent/docker-compose.yaml.new /opt/docker/flzx-agent/docker-compose.yaml
if docker container inspect flzx-agent >/dev/null 2>&1; then
  docker rm -f flzx-agent >/dev/null
fi
docker compose -f /opt/docker/flzx-agent/docker-compose.yaml run --rm --no-deps --entrypoint /bin/sh flzx-agent -c 'rm -f /etc/flzx-agent/.uninstalled'
docker compose -f /opt/docker/flzx-agent/docker-compose.yaml up -d
)`,
		owner, version, privilegedLine, value(panelAddr), value(secret))
}

func (h *Handler) nodeUpdateOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req struct {
		Nodes []repo.NodeOrderUpdate `json:"nodes"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if len(req.Nodes) > maxOrderItems {
		response.WriteJSON(w, response.ErrDefault(fmt.Sprintf("单次排序最多支持 %d 项", maxOrderItems)))
		return
	}
	if err := h.repo.UpdateNodeOrders(req.Nodes, time.Now().UnixMilli()); err != nil {
		if errors.Is(err, repo.ErrNodeNotFound) {
			response.WriteJSON(w, response.ErrDefault(err.Error()))
			return
		}
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) nodeDismissExpiryReminder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	if req.ID <= 0 {
		response.WriteJSON(w, response.ErrDefault("服务器ID不能为空"))
		return
	}
	if err := h.repo.UpdateNodeExpiryReminderDismissed(req.ID, 1); err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OKEmpty())
}

func (h *Handler) nodeBatchDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return
	}
	ids, err := batchIDsFromValues(req["ids"])
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return
	}
	uninstall := asBool(req["uninstall"], false)
	summary := nodeBatchDeleteResult{}
	for _, id := range ids {
		result, err := h.deleteNode(id, uninstall)
		if err != nil {
			summary.Failed++
			if errors.Is(err, repo.ErrNodeDeleteBlocked) || errors.Is(err, errNodeDeleteBusy) {
				summary.Warnings = append(summary.Warnings, err.Error())
			}
			continue
		}
		summary.add(result)
	}
	response.WriteJSON(w, response.OK(summary))
}

func (h *Handler) deleteNodeByID(id int64) error {
	return h.repo.DeleteNodeCascade(id)
}

// Agent uninstall outcomes reported to the panel when a server is deleted.
const (
	nodeUninstallDone        = "done"        // the agent confirmed and is removing itself
	nodeUninstallPending     = "pending"     // offline: it uninstalls when it reconnects
	nodeUninstallUnsupported = "unsupported" // the agent is too old to uninstall itself
)

type nodeDeleteResult struct {
	Uninstall string   `json:"uninstall,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

type nodeBatchDeleteResult struct {
	Deleted     int      `json:"deleted"`
	Failed      int      `json:"failed"`
	Uninstalled int      `json:"uninstalled"`
	Pending     int      `json:"pending"`
	Unsupported int      `json:"unsupported"`
	Warnings    []string `json:"warnings,omitempty"`
}

func (s *nodeBatchDeleteResult) add(r nodeDeleteResult) {
	s.Deleted++
	switch r.Uninstall {
	case nodeUninstallDone:
		s.Uninstalled++
	case nodeUninstallPending:
		s.Pending++
	case nodeUninstallUnsupported:
		s.Unsupported++
	}
	s.Warnings = append(s.Warnings, r.Warnings...)
}

// deleteNode validates deletability before uninstalling the agent, then
// deletes the server record while re-checking consistency inside the DB tx.
func (h *Handler) deleteNode(id int64, uninstall bool) (nodeDeleteResult, error) {
	var result nodeDeleteResult
	if h.hasReservedPortsOnNode(id) {
		return result, errNodeDeleteBusy
	}
	if err := h.repo.CheckNodeDeletable(id); err != nil {
		return result, err
	}
	if uninstall {
		node, err := h.repo.GetNodeByID(id)
		if err != nil {
			return result, err
		}
		if node != nil {
			result = h.uninstallNodeAgent(node)
		}
	}
	h.forwardPortMu.Lock()
	defer h.forwardPortMu.Unlock()
	if h.hasReservedPortsOnNode(id) {
		return result, errNodeDeleteBusy
	}
	return result, h.deleteNodeByID(id)
}

func (h *Handler) uninstallNodeAgent(node *model.Node) nodeDeleteResult {
	var result nodeDeleteResult
	warn := func(format string, args ...interface{}) {
		result.Warnings = append(result.Warnings, node.Name+"："+fmt.Sprintf(format, args...))
	}
	if h.wsServer != nil && h.wsServer.IsNodeOnline(node.ID) {
		_, err := h.wsServer.SendCommand(node.ID, "UninstallAgent", nil, 15*time.Second)
		if err == nil {
			result.Uninstall = nodeUninstallDone
			return result
		}
		if strings.Contains(err.Error(), "未知命令") {
			warn("agent 版本过旧，不支持自动卸载，请在服务器上手动卸载")
			result.Uninstall = nodeUninstallUnsupported
			return result
		}
		warn("卸载命令未确认（%v），将在 agent 重新连接时卸载", err)
	}
	if err := h.repo.AddNodeUninstall(node.Secret, node.Name, time.Now()); err != nil {
		warn("记录待卸载失败：%v，请在服务器上手动卸载", err)
		return result
	}
	result.Uninstall = nodeUninstallPending
	return result
}

// normalizeNodeRenewalCycle accepts "month", "quarter", "year" and "<n>m" /
// "<n>y"; "" for anything else (no cycle).
func normalizeNodeRenewalCycle(v string) string {
	return model.CanonicalRenewalCycle(model.RenewalCycleMonths(strings.ToLower(strings.TrimSpace(v))))
}
