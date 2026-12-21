package ws

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"go-backend/internal/auth"
	"go-backend/internal/security"
	"go-backend/internal/store/repo"
)

type encryptedMessage struct {
	Encrypted bool   `json:"encrypted"`
	Data      string `json:"data"`
	Timestamp int64  `json:"timestamp"`
}

type broadcastMessage struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
	Data string `json:"data"`
}

type connWrap struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

type nodeSession struct {
	nodeID int64
	secret string
	conn   *connWrap
	crypto *security.AESCrypto // 缓存的 AES 加密器，避免每条消息重建
}

type adminSession struct {
	userID int64
	claims auth.Claims
	conn   *connWrap
}

type commandResponse struct {
	Type      string          `json:"type"`
	Success   bool            `json:"success"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data,omitempty"`
	RequestID string          `json:"requestId,omitempty"`
}

type pendingRequest struct {
	nodeID int64
	ch     chan CommandResult
}

const (
	wsPingPeriod  = 15 * time.Second
	wsPongWait    = 45 * time.Second
	wsWriteWait   = 5 * time.Second
	wsAuthTimeout = 5 * time.Second
	// 10,000 ports x 4 counters x 2 generations, including JSON, AEAD
	// and base64. Keep this in sync with the agent's wsMaxReadBytes.
	wsNodeReadLimit       = 16 << 20
	wsRealtimeLimit       = 4 << 20
	wsAdminReadLimit      = 16 << 10
	wsUninstallReadLimit  = 64 << 10
	wsMaxPendingAdminAuth = 64
)

type CommandResult struct {
	// Keep the original numeric representation for 64-bit kernel counters.
	KernelData json.RawMessage        `json:"-"`
	Type       string                 `json:"type"`
	Success    bool                   `json:"success"`
	Message    string                 `json:"message"`
	Data       map[string]interface{} `json:"data,omitempty"`
}

type Server struct {
	repo             *repo.Repository
	jwtSecret        string
	upgrader         websocket.Upgrader
	onNodeOnline     func(nodeID int64)
	onNodeMetric     func(nodeID int64, info SystemInfo)
	getUserAuthState func(userID int64) (*auth.UserAuthState, error)

	mu      sync.RWMutex
	admins  map[*adminSession]struct{}
	nodes   map[int64]*nodeSession
	pending map[string]pendingRequest
	// lastMetric holds each online node's latest broadcast metric message, so
	// a page that connects between agent reports shows metrics right away
	// instead of waiting for the next report.
	lastMetric       map[int64]string
	pendingAdminAuth chan struct{}
}

type SystemInfo struct {
	Uptime           uint64  `json:"uptime"`
	BytesReceived    uint64  `json:"bytes_received"`
	BytesTransmitted uint64  `json:"bytes_transmitted"`
	CPUUsage         float64 `json:"cpu_usage"`
	MemoryUsage      float64 `json:"memory_usage"`
	DiskUsage        float64 `json:"disk_usage"`
	Load1            float64 `json:"load1"`
	Load5            float64 `json:"load5"`
	Load15           float64 `json:"load15"`
	TCPConns         int64   `json:"tcp_conns"`
	UDPConns         int64   `json:"udp_conns"`
	NetInSpeed       int64   `json:"net_in_speed"`
	NetOutSpeed      int64   `json:"net_out_speed"`
	// Reported by agents from this release on; zero from older ones.
	CPUCores  int    `json:"cpu_cores,omitempty"`
	MemUsed   uint64 `json:"mem_used,omitempty"`
	MemTotal  uint64 `json:"mem_total,omitempty"`
	DiskUsed  uint64 `json:"disk_used,omitempty"`
	DiskTotal uint64 `json:"disk_total,omitempty"`
	// Reported by agents from 3.9.0 on.
	SwapUsed     uint64 `json:"swap_used,omitempty"`
	SwapTotal    uint64 `json:"swap_total,omitempty"`
	ProcessCount int64  `json:"process_count,omitempty"`
	// Host comes with a connection's first report and when it changes.
	Host *HostFacts `json:"host,omitempty"`
}

// HostFacts describes the machine an agent runs on.
type HostFacts struct {
	OS             string `json:"os"`
	Kernel         string `json:"kernel"`
	Arch           string `json:"arch"`
	CPUName        string `json:"cpu_name"`
	Virtualization string `json:"virtualization"`
}

func (s *Server) SetNodeOnlineHook(fn func(nodeID int64)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onNodeOnline = fn
	s.mu.Unlock()
}

// IsNodeOnline reports whether the node has a live agent connection.
func (s *Server) IsNodeOnline(nodeID int64) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.nodes[nodeID]
	return ok
}

func (s *Server) SetNodeMetricHook(fn func(nodeID int64, info SystemInfo)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onNodeMetric = fn
	s.mu.Unlock()
}

func NewServer(repo *repo.Repository, jwtSecret string) *Server {
	return &Server{
		repo:             repo,
		jwtSecret:        jwtSecret,
		admins:           make(map[*adminSession]struct{}),
		nodes:            make(map[int64]*nodeSession),
		pending:          make(map[string]pendingRequest),
		lastMetric:       make(map[int64]string),
		pendingAdminAuth: make(chan struct{}, wsMaxPendingAdminAuth),
	}
}

// SetOriginCheck configures the upgrader before the router starts serving.
func (s *Server) SetOriginCheck(check func(*http.Request) bool) {
	s.upgrader.CheckOrigin = check
}

func (s *Server) SetUserAuthStateLookup(fn func(userID int64) (*auth.UserAuthState, error)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.getUserAuthState = fn
	s.mu.Unlock()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	typeVal := query.Get("type")
	if query.Has("secret") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if typeVal == "1" {
		secret := strings.TrimSpace(r.Header.Get("X-Node-Secret"))
		if secret == "" {
			secret = strings.TrimSpace(r.Header.Get("Authorization"))
		}
		if secret == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		node, err := s.repo.GetNodeBySecret(secret)
		if err != nil || node == nil {
			if err == nil && s.serveUninstalledNode(w, r, secret) {
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		s.handleNode(w, r, node.ID, secret)
		return
	}

	if typeVal == "0" {
		if token := strings.TrimSpace(r.Header.Get("Authorization")); token != "" {
			userID, claims, ok := s.authenticateAdminToken(token)
			if !ok {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			s.handleAdmin(w, r, userID, claims)
			return
		}
		if query.Get("session") == "1" || len(r.CookiesNamed(auth.BrowserCookie)) > 0 {
			if r.Header.Get("Origin") != "" && s.repo != nil {
				claims, ok := s.repo.BrowserClaims(auth.CookieDigest(r, s.jwtSecret))
				id, err := strconv.ParseInt(claims.Sub, 10, 64)
				if ok && err == nil && claims.RoleID == 0 && s.validateAdminSession(id, claims) {
					s.handleAdmin(w, r, id, claims)
					return
				}
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		s.handleAdminWithMessageAuth(w, r)
		return
	}

	http.Error(w, "bad request", http.StatusBadRequest)
}

func (s *Server) authenticateAdminToken(token string) (int64, auth.Claims, bool) {
	claims, ok := auth.ValidateToken(token, s.jwtSecret)
	if !ok {
		return 0, auth.Claims{}, false
	}
	userID, err := strconv.ParseInt(claims.Sub, 10, 64)
	if err != nil {
		return 0, auth.Claims{}, false
	}
	// Only the admin can log in, so only the admin gets live updates.
	if claims.RoleID != 0 || !s.validateAdminSession(userID, claims) {
		return 0, auth.Claims{}, false
	}
	return userID, claims, true
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request, userID int64, claims auth.Claims) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.serveAdminConn(conn, userID, claims)
}

func (s *Server) handleAdminWithMessageAuth(w http.ResponseWriter, r *http.Request) {
	if s.pendingAdminAuth != nil {
		select {
		case s.pendingAdminAuth <- struct{}{}:
		default:
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
	}
	released := false
	releaseSlot := func() {
		if s.pendingAdminAuth != nil && !released {
			released = true
			<-s.pendingAdminAuth
		}
	}
	defer releaseSlot()

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(wsAdminReadLimit)
	_ = conn.SetReadDeadline(time.Now().Add(wsAuthTimeout))
	msgType, payload, err := conn.ReadMessage()
	if err != nil || msgType != websocket.TextMessage {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4401, "forbidden"), time.Now().Add(wsWriteWait))
		_ = conn.Close()
		return
	}
	var authMsg struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(payload, &authMsg); err != nil || authMsg.Type != "auth" {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4401, "forbidden"), time.Now().Add(wsWriteWait))
		_ = conn.Close()
		return
	}
	userID, claims, ok := s.authenticateAdminToken(strings.TrimSpace(authMsg.Token))
	if !ok {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4401, "forbidden"), time.Now().Add(wsWriteWait))
		_ = conn.Close()
		return
	}
	releaseSlot()
	s.serveAdminConn(conn, userID, claims)
}

func (s *Server) serveAdminConn(conn *websocket.Conn, userID int64, claims auth.Claims) {
	conn.SetReadLimit(wsAdminReadLimit)
	cw := &connWrap{conn: conn}
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})
	done := make(chan struct{})
	session := &adminSession{userID: userID, claims: claims, conn: cw}
	go startKeepalive(cw, done, func() bool {
		return s.validateAdminSession(session.userID, session.claims)
	})

	s.registerRealtime(cw, func() { s.admins[session] = struct{}{} })

	defer func() {
		close(done)
		s.mu.Lock()
		delete(s.admins, session)
		s.mu.Unlock()
		_ = conn.Close()
	}()

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func (s *Server) handleNode(w http.ResponseWriter, r *http.Request, nodeID int64, secret string) {
	nodeCrypto, err := security.NewAESCrypto(secret)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(wsNodeReadLimit)
	cw := &connWrap{conn: conn}
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsPongWait))
	})
	done := make(chan struct{})
	go startKeepalive(cw, done, nil)

	version := r.URL.Query().Get("version")

	s.mu.Lock()
	if old, ok := s.nodes[nodeID]; ok {
		_ = old.conn.conn.Close()
	}
	ns := &nodeSession{nodeID: nodeID, secret: secret, conn: cw, crypto: nodeCrypto}
	s.nodes[nodeID] = ns
	s.mu.Unlock()

	_ = s.repo.UpdateNodeOnline(nodeID, 1, version)
	s.broadcastStatus(nodeID, 1)

	s.mu.RLock()
	onlineHook := s.onNodeOnline
	s.mu.RUnlock()
	if onlineHook != nil {
		go onlineHook(nodeID)
	}

	defer func() {
		close(done)
		needOfflineBroadcast := false
		s.mu.Lock()
		current, ok := s.nodes[nodeID]
		if ok && current.conn != nil && current.conn.conn == conn {
			delete(s.nodes, nodeID)
			needOfflineBroadcast = true
		}
		if needOfflineBroadcast {
			delete(s.lastMetric, nodeID)
		}
		s.mu.Unlock()
		if needOfflineBroadcast {
			s.failPendingForNode(nodeID, "服务器连接已断开")
			_ = s.repo.UpdateNodeStatus(nodeID, 0)
			s.broadcastStatus(nodeID, 0)

		}
		_ = conn.Close()
	}()

	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}

		msg, ok := decryptNodePayload(payload, ns.crypto, secret)
		if !ok {
			log.Printf("node %d: dropped unencrypted or invalid encrypted websocket message", nodeID)
			continue
		}
		// Large receipts belong to one pending command, never to the
		// dashboard. Only a fully reassembled and authenticated message
		// reaches the accounting transaction.
		if s.tryResolvePending(nodeID, msg) || len(payload) > wsRealtimeLimit {
			continue
		}

		var parsed struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(msg), &parsed) == nil && parsed.Type != "" {
			switch parsed.Type {
			case "metric":
				// Agent 新版指标消息：{type:"metric", data:{...}}
				var envelope struct {
					Data json.RawMessage `json:"data"`
				}
				if err := json.Unmarshal([]byte(msg), &envelope); err == nil && len(envelope.Data) > 0 {
					// 解析 SystemInfo 并调用 hook
					var sysInfo SystemInfo
					if json.Unmarshal(envelope.Data, &sysInfo) == nil {
						s.mu.RLock()
						onMetric := s.onNodeMetric
						s.mu.RUnlock()
						if onMetric != nil {
							onMetric(nodeID, sysInfo)
						}
					}
					// 广播内层 data 给前端（保持平坦结构兼容性）
					s.broadcastTyped(nodeID, "metric", string(envelope.Data))
				}
				continue
			default:
				// Unknown typed messages still get broadcast so future
				// agent message types are not silently lost.
				s.broadcastInfo(nodeID, msg)
				continue
			}
		}

		s.broadcastInfo(nodeID, msg)
	}
}

func newRequestID(prefix string) string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return prefix + "_" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

func (s *Server) SendCommand(nodeID int64, cmdType string, data interface{}, timeout time.Duration) (CommandResult, error) {
	return s.SendCommandContext(context.Background(), nodeID, cmdType, data, timeout)
}

func (s *Server) SendCommandContext(ctx context.Context, nodeID int64, cmdType string, data interface{}, timeout time.Duration) (CommandResult, error) {
	if s == nil {
		return CommandResult{}, errors.New("server not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	if strings.TrimSpace(cmdType) == "" {
		return CommandResult{}, errors.New("command type is empty")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	s.mu.RLock()
	ns, ok := s.nodes[nodeID]
	s.mu.RUnlock()
	if !ok || ns == nil || ns.conn == nil || ns.conn.conn == nil {
		return CommandResult{}, errors.New("服务器不在线")
	}

	requestID := newRequestID(strconv.FormatInt(nodeID, 10))
	ch := make(chan CommandResult, 1)

	s.mu.Lock()
	s.pending[requestID] = pendingRequest{nodeID: nodeID, ch: ch}
	s.mu.Unlock()

	cleanup := func() {
		s.mu.Lock()
		if p, exists := s.pending[requestID]; exists {
			delete(s.pending, requestID)
			close(p.ch)
		}
		s.mu.Unlock()
	}

	cmdPayload := map[string]interface{}{
		"type":      cmdType,
		"data":      data,
		"requestId": requestID,
	}
	if cmdType == "TcpPing" {
		// The agent counts queueing and execution against the same budget.
		cmdPayload["timeoutMs"] = timeout.Milliseconds()
	}
	rawCmd, err := json.Marshal(cmdPayload)
	if err != nil {
		cleanup()
		return CommandResult{}, err
	}

	if ns.crypto == nil {
		cleanup()
		return CommandResult{}, errors.New("节点加密会话未初始化")
	}
	encrypted, err := ns.crypto.Encrypt(rawCmd)
	if err != nil {
		cleanup()
		return CommandResult{}, err
	}
	wrapper := map[string]interface{}{
		"encrypted": true,
		"data":      encrypted,
		"timestamp": time.Now().UnixMilli(),
	}
	messageData, err := json.Marshal(wrapper)
	if err != nil {
		cleanup()
		return CommandResult{}, err
	}

	if len(messageData) > wsNodeReadLimit {
		cleanup()
		return CommandResult{}, errors.New("节点命令加密后超过 16 MiB，请减少单节点配置")
	}
	err = writeWSMessage(ns.conn, websocket.TextMessage, messageData)
	if err != nil {
		cleanup()
		return CommandResult{}, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case result, ok := <-ch:
		if !ok {
			return CommandResult{}, errors.New("命令通道已关闭")
		}
		if !result.Success {
			if strings.TrimSpace(result.Message) == "" {
				result.Message = "命令执行失败"
			}
			return result, errors.New(result.Message)
		}
		return result, nil
	case <-ctx.Done():
		cleanup()
		return CommandResult{}, ctx.Err()
	case <-timer.C:
		cleanup()
		return CommandResult{}, errors.New("等待服务器响应超时")
	}
}

func (s *Server) tryResolvePending(nodeID int64, message string) bool {
	if s == nil || !strings.Contains(message, "\"requestId\"") {
		return false
	}
	var resp commandResponse
	if err := json.Unmarshal([]byte(message), &resp); err != nil || strings.TrimSpace(resp.RequestID) == "" {
		return false
	}

	s.mu.Lock()
	p, ok := s.pending[resp.RequestID]
	if !ok || p.nodeID != nodeID {
		s.mu.Unlock()
		return true
	}
	delete(s.pending, resp.RequestID)
	s.mu.Unlock()

	result := CommandResult{
		Type:    resp.Type,
		Success: resp.Success,
		Message: resp.Message,
	}
	if resp.Type == "KernelApplyResponse" || resp.Type == "KernelStatusResponse" {
		result.KernelData = resp.Data
	} else if len(resp.Data) > 0 {
		var data map[string]interface{}
		if err := json.Unmarshal(resp.Data, &data); err == nil {
			result.Data = data
		}
	}

	select {
	case p.ch <- result:
	default:
	}
	close(p.ch)
	return true
}

func (s *Server) failPendingForNode(nodeID int64, message string) {
	if s == nil {
		return
	}

	type pair struct {
		id string
		pr pendingRequest
	}
	items := make([]pair, 0)

	s.mu.Lock()
	for id, pr := range s.pending {
		if pr.nodeID != nodeID {
			continue
		}
		items = append(items, pair{id: id, pr: pr})
		delete(s.pending, id)
	}
	s.mu.Unlock()

	for _, item := range items {
		select {
		case item.pr.ch <- CommandResult{Success: false, Message: message}:
		default:
		}
		close(item.pr.ch)
	}
}

func (s *Server) broadcastStatus(nodeID int64, status int) {
	payload := map[string]interface{}{
		"id":   strconv.FormatInt(nodeID, 10),
		"type": "status",
		"data": status,
	}
	raw, _ := json.Marshal(payload)
	s.broadcastToRealtime(string(raw))
}

func (s *Server) broadcastInfo(nodeID int64, data string) {
	payload := broadcastMessage{ID: nodeID, Type: "info", Data: data}
	raw, _ := json.Marshal(payload)
	s.broadcastToRealtime(string(raw))
}

func (s *Server) broadcastTyped(nodeID int64, msgType string, data string) {
	payload := broadcastMessage{ID: nodeID, Type: msgType, Data: data}
	raw, _ := json.Marshal(payload)
	if msgType == "metric" {
		s.mu.Lock()
		if _, online := s.nodes[nodeID]; online {
			s.lastMetric[nodeID] = string(raw)
		}
		s.mu.Unlock()
	}
	s.broadcastToRealtime(string(raw))
}

// registerRealtime adds a realtime (admin or monitor) session and sends it the
// latest metric of every online node. The connection's write lock is held
// across both steps, so a broadcast racing with the registration is written
// after the replayed metrics and never gets overwritten by an older one.
func (s *Server) registerRealtime(cw *connWrap, add func()) {
	cw.mu.Lock()
	defer cw.mu.Unlock()

	s.mu.Lock()
	add()
	replay := make([]string, 0, len(s.lastMetric))
	for _, msg := range s.lastMetric {
		replay = append(replay, msg)
	}
	s.mu.Unlock()

	for _, msg := range replay {
		_ = cw.conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
		err := cw.conn.WriteMessage(websocket.TextMessage, []byte(msg))
		_ = cw.conn.SetWriteDeadline(time.Time{})
		if err != nil {
			return
		}
	}
}

func (s *Server) broadcastToRealtime(message string) {
	s.mu.RLock()
	admins := make([]*adminSession, 0, len(s.admins))
	for c := range s.admins {
		admins = append(admins, c)
	}
	s.mu.RUnlock()

	for _, c := range admins {
		if c == nil || c.conn == nil || c.conn.conn == nil {
			continue
		}
		if c.claims.SessionHash != "" && !s.validateAdminSession(c.userID, c.claims) {
			_ = c.conn.conn.Close()
			continue
		}
		err := writeWSMessage(c.conn, websocket.TextMessage, []byte(message))
		if err != nil {
			log.Printf("websocket broadcast failed: %v", err)
		}
	}
}

func decryptNodePayload(payload []byte, crypto *security.AESCrypto, secret string) (string, bool) {
	c := crypto
	if c == nil && strings.TrimSpace(secret) != "" {
		c, _ = security.NewAESCrypto(secret)
	}
	if c == nil {
		return "", false
	}
	var wrap encryptedMessage
	if err := json.Unmarshal(payload, &wrap); err != nil || !wrap.Encrypted || strings.TrimSpace(wrap.Data) == "" {
		return "", false
	}
	plain, err := c.Decrypt(wrap.Data)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

// CloseRevoked checks just this account, without holding the connection lock
// across database access. A revoked device must not wait for the next ping.
func (s *Server) CloseRevoked(id int64) {
	if s == nil {
		return
	}
	s.mu.RLock()
	var sessions []*adminSession
	for c := range s.admins {
		if c.userID == id {
			sessions = append(sessions, c)
		}
	}
	s.mu.RUnlock()
	for _, c := range sessions {
		if !s.validateAdminSession(id, c.claims) {
			_ = c.conn.conn.Close()
		}
	}
}

func (s *Server) validateAdminSession(userID int64, claims auth.Claims) bool {
	if s == nil {
		return false
	}
	if claims.Exp <= time.Now().Unix() {
		return false
	}
	if claims.SessionHash != "" {
		if s.repo == nil {
			return false
		}
		current, ok := s.repo.BrowserClaims(claims.SessionHash)
		if !ok || current.Sub != claims.Sub || current.RoleID != 0 {
			return false
		}
	}
	if s.getUserAuthState == nil {
		return true
	}
	state, err := s.getUserAuthState(userID)
	if err != nil || state == nil || state.Status != 1 || state.RoleID != claims.RoleID || !claims.MatchesCredentialVersion(state.PasswordChangedAt) || state.MustChangePassword {
		return false
	}
	return true
}

func writeWSMessage(cw *connWrap, messageType int, payload []byte) error {
	if cw == nil || cw.conn == nil {
		return errors.New("websocket connection not initialized")
	}
	cw.mu.Lock()
	defer cw.mu.Unlock()

	wait := wsWriteWait
	if len(payload) > 1<<20 {
		wait = 30 * time.Second
	}
	_ = cw.conn.SetWriteDeadline(time.Now().Add(wait))
	defer cw.conn.SetWriteDeadline(time.Time{})
	if len(payload) <= 64<<10 {
		return cw.conn.WriteMessage(messageType, payload)
	}

	// Native continuation frames keep a snapshot atomic on the wire.
	writer, err := cw.conn.NextWriter(messageType)
	if err != nil {
		return err
	}
	for len(payload) > 0 {
		n := min(len(payload), 64<<10)
		if _, err := writer.Write(payload[:n]); err != nil {
			return err
		}
		payload = payload[n:]
	}
	return writer.Close()
}

func startKeepalive(cw *connWrap, done <-chan struct{}, validate func() bool) {
	if cw == nil || cw.conn == nil {
		return
	}
	ticker := time.NewTicker(wsPingPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if validate != nil && !validate() {
				_ = cw.conn.Close()
				return
			}
			err := writeWSMessage(cw, websocket.PingMessage, nil)
			if err != nil {
				_ = cw.conn.Close()
				return
			}
		}
	}
}
