package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"flzx-agent/internal/crypto"
	"flzx-agent/internal/updater"
	"github.com/gorilla/websocket"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/load"
	"github.com/shirou/gopsutil/v3/mem"
	psnet "github.com/shirou/gopsutil/v3/net"
)

// SystemInfo 系统信息结构体
type SystemInfo struct {
	AgentUpdate      *updater.Status `json:"agentUpdate,omitempty"`
	Uptime           uint64          `json:"uptime"`
	BytesReceived    uint64          `json:"bytes_received"`
	BytesTransmitted uint64          `json:"bytes_transmitted"`
	CPUUsage         float64         `json:"cpu_usage"`
	MemoryUsage      float64         `json:"memory_usage"`
	DiskUsage        float64         `json:"disk_usage"`
	Load1            float64         `json:"load1"`
	Load5            float64         `json:"load5"`
	Load15           float64         `json:"load15"`
	TCPConns         int64           `json:"tcp_conns"`
	UDPConns         int64           `json:"udp_conns"`
	NetInSpeed       int64           `json:"net_in_speed"`
	NetOutSpeed      int64           `json:"net_out_speed"`
	CPUCores         int             `json:"cpu_cores,omitempty"`
	MemUsed          uint64          `json:"mem_used,omitempty"`
	MemTotal         uint64          `json:"mem_total,omitempty"`
	DiskUsed         uint64          `json:"disk_used,omitempty"`
	DiskTotal        uint64          `json:"disk_total,omitempty"`
	SwapUsed         uint64          `json:"swap_used,omitempty"`
	SwapTotal        uint64          `json:"swap_total,omitempty"`
	ProcessCount     int64           `json:"process_count,omitempty"`
	Host             *HostFacts      `json:"host,omitempty"`
}

// NetworkStats 网络统计信息
type NetworkStats struct {
	BytesReceived    uint64 `json:"bytes_received"`
	BytesTransmitted uint64 `json:"bytes_transmitted"`
	BytesRecvDelta   uint64 `json:"bytes_recv_delta"`
	BytesSentDelta   uint64 `json:"bytes_sent_delta"`
}

// CPUInfo CPU信息
type CPUInfo struct {
	Usage float64 `json:"usage"`
	Cores int     `json:"cores"`
}

// MemoryInfo 内存信息
type MemoryInfo struct {
	Usage float64 `json:"usage"`
	Used  uint64  `json:"used"`
	Total uint64  `json:"total"`
}

// DiskInfo 磁盘信息
type DiskInfo struct {
	Usage float64 `json:"usage"`
	Used  uint64  `json:"used"`
	Total uint64  `json:"total"`
}

// LoadInfo 负载信息
type LoadInfo struct {
	Load1  float64 `json:"load1"`
	Load5  float64 `json:"load5"`
	Load15 float64 `json:"load15"`
}

// ConnectionInfo 连接信息
type ConnectionInfo struct {
	TCPConns int64 `json:"tcp_conns"`
	UDPConns int64 `json:"udp_conns"`
}

// CommandMessage 命令消息结构体
type CommandMessage struct {
	Type      string      `json:"type"`
	Data      interface{} `json:"data"`
	RequestId string      `json:"requestId,omitempty"`
	TimeoutMS int64       `json:"timeoutMs,omitempty"` // 整条命令的预算，包含排队时间
}

// CommandResponse 命令响应结构体
type CommandResponse struct {
	Type      string      `json:"type"`
	Success   bool        `json:"success"`
	Message   string      `json:"message"`
	Data      interface{} `json:"data,omitempty"`
	RequestId string      `json:"requestId,omitempty"`
}

// TcpPingRequest TCP ping请求结构体
type TcpPingRequest struct {
	IP        string `json:"ip"`
	Port      int    `json:"port"`
	Count     int    `json:"count"`
	Timeout   int    `json:"timeout"` // 超时时间(毫秒)
	RequestId string `json:"requestId,omitempty"`
}

// TcpPingResponse TCP ping响应结构体
type TcpPingResponse struct {
	IP           string  `json:"ip"`
	Port         int     `json:"port"`
	Success      bool    `json:"success"`
	AverageTime  float64 `json:"averageTime"` // 平均连接时间(ms)
	PacketLoss   float64 `json:"packetLoss"`  // 连接失败率(%)
	ErrorMessage string  `json:"errorMessage,omitempty"`
	RequestId    string  `json:"requestId,omitempty"`
}

const (
	reporterReadWait            = 60 * time.Second
	reporterWriteWait           = 5 * time.Second
	wsPingInterval              = 20 * time.Second
	initialBackoff              = 2 * time.Second
	maxBackoff                  = 2 * time.Minute
	defaultMetricReportInterval = 5 * time.Second
	maxConcurrentTCPPings       = 8
	maxQueuedTCPPings           = 256
	maxConcurrentReadCommands   = 16
	// Maximum encrypted message in both directions. Keep aligned with
	// wsNodeReadLimit on the panel. Inline config keeps its own 4 MiB cap.
	wsMaxReadBytes              = 16 << 20
	maxDecompressedMessageBytes = 4 << 20
	maxTCPPingCount             = 20
	maxTCPPingTimeoutMS         = 10000
)

type WebSocketReporter struct {
	addr           string
	secret         string
	version        string
	conn           *websocket.Conn
	curBackoff     time.Duration
	pingInterval   time.Duration
	ctx            context.Context
	cancel         context.CancelFunc
	connected      bool
	connecting     bool
	connMutex      sync.Mutex
	aesCrypto      *crypto.AESCrypto
	tcpPingQueue   chan queuedTCPPing
	readCommandSem chan struct{}
	workers        sync.WaitGroup
	hostFacts      *hostFactsTracker
}

var wsDial = func(dialer *websocket.Dialer, rawURL string, header http.Header) (*websocket.Conn, *http.Response, error) {
	return dialer.Dial(rawURL, header)
}

// NewWebSocketReporter 创建一个新的WebSocket报告器
func NewWebSocketReporter(serverURL string, secret string) *WebSocketReporter {
	ctx, cancel := context.WithCancel(context.Background())

	aesCrypto, err := crypto.NewAESCrypto(secret)
	if err != nil {
		fmt.Printf("❌ 创建 AES 加密器失败: %v\n", err)
		aesCrypto = nil
	} else {
		fmt.Printf("🔐 AES 加密器创建成功\n")
	}

	return &WebSocketReporter{
		addr:           serverURL,
		secret:         secret,
		curBackoff:     initialBackoff,
		pingInterval:   defaultMetricReportInterval,
		ctx:            ctx,
		cancel:         cancel,
		aesCrypto:      aesCrypto,
		tcpPingQueue:   make(chan queuedTCPPing, maxQueuedTCPPings),
		readCommandSem: make(chan struct{}, maxConcurrentReadCommands),
		hostFacts:      newHostFactsTracker(),
	}
}

// StartWebSocketReporter 使用配置字段启动WebSocket报告器
func StartWebSocketReporter(addr string, secret string, version string) *WebSocketReporter {
	fullURL, err := buildWebSocketURL(addr, version)
	if err != nil {
		fmt.Printf("❌ WebSocket配置无效: %v\n", err)
	} else {
		fmt.Printf("🔗 WebSocket连接URL: %s\n", sanitizeWebSocketURL(fullURL))
	}

	reporter := NewWebSocketReporter(addr, secret)
	reporter.version = version
	reporter.Start()
	return reporter
}

// Start 启动WebSocket报告器
func (w *WebSocketReporter) Start() {
	w.startTCPPingWorkers()
	w.workers.Add(1)
	go func() {
		defer w.workers.Done()
		w.run()
	}()
}

// Stop 停止WebSocket报告器
func (w *WebSocketReporter) Stop() {
	w.cancel()
	w.connMutex.Lock()
	if w.conn != nil {
		w.conn.Close()
	}
	w.connMutex.Unlock()
	w.workers.Wait()
}

func backoffWithJitter(base time.Duration) time.Duration {
	return time.Duration(float64(base) * (0.75 + rand.Float64()*0.5))
}

func (w *WebSocketReporter) run() {
	for {
		select {
		case <-w.ctx.Done():
			return
		default:
			w.connMutex.Lock()
			needConnect := !w.connected && !w.connecting
			w.connMutex.Unlock()

			if needConnect {
				if err := w.connect(); err != nil {
					wait := backoffWithJitter(w.curBackoff)
					fmt.Printf("❌ WebSocket连接失败: %v，%v后重试\n", err, wait)
					w.curBackoff *= 2
					if w.curBackoff > maxBackoff {
						w.curBackoff = maxBackoff
					}
					select {
					case <-time.After(wait):
						continue
					case <-w.ctx.Done():
						return
					}
				}
				w.curBackoff = initialBackoff
			}

			w.connMutex.Lock()
			connected := w.connected
			w.connMutex.Unlock()
			if connected {
				w.handleConnection()
			} else {
				wait := backoffWithJitter(w.curBackoff)
				select {
				case <-time.After(wait):
					continue
				case <-w.ctx.Done():
					return
				}
			}
		}
	}
}

func (w *WebSocketReporter) connect() error {
	w.connMutex.Lock()
	defer w.connMutex.Unlock()

	if w.connecting || w.connected {
		return nil
	}

	w.connecting = true
	defer func() {
		w.connecting = false
	}()

	targetURL, err := buildWebSocketURL(w.addr, w.version)
	if err != nil {
		return err
	}
	if strings.TrimSpace(w.secret) == "" || w.aesCrypto == nil {
		return fmt.Errorf("节点密钥未配置或加密器未初始化，拒绝建立未加密连接")
	}

	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 10 * time.Second

	header := http.Header{}
	header.Set("X-Node-Secret", w.secret)
	header.Set("Authorization", w.secret)

	conn, resp, err := wsDial(&dialer, targetURL, header)
	if err != nil {
		return fmt.Errorf("连接WebSocket失败: %s => %s", sanitizeWebSocketURL(targetURL), formatWebSocketDialError(err, resp))
	}

	if w.conn != nil && w.connected {
		conn.Close()
		return nil
	}

	conn.SetReadLimit(wsMaxReadBytes)
	w.conn = conn
	w.connected = true
	_ = conn.SetReadDeadline(time.Now().Add(reporterReadWait))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(reporterReadWait))
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(reporterWriteWait))
	})
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(reporterReadWait))
	})

	w.conn.SetCloseHandler(func(code int, text string) error {
		w.connMutex.Lock()
		if w.conn == conn {
			w.connected = false
		}
		w.connMutex.Unlock()
		return nil
	})

	fmt.Printf("✅ WebSocket连接建立成功 (%s)\n", sanitizeWebSocketURL(targetURL))
	return nil
}

func buildWebSocketURL(addr string, version string) (string, error) {
	normalizedAddr, err := PanelHost(addr)
	if err != nil {
		return "", err
	}
	query := "/system-info?type=1&version=" + url.QueryEscape(version)
	return "wss://" + normalizedAddr + query, nil
}

// PanelHost parses exactly the authority the agent will dial. Paths belong
// to the browser UI and are discarded. A bare IPv6 address needs brackets.
func PanelHost(addr string) (string, error) {
	raw := strings.TrimSpace(addr)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", fmt.Errorf("面板地址为空或包含空白字符，请检查 FLZX_AGENT_ADDR 或 config.json 中的 addr")
	}
	if ip, err := netip.ParseAddr(raw); err == nil && ip.Is6() && ip.Zone() == "" {
		return "[" + ip.String() + "]", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("面板地址格式无效，请检查主机名与端口")
	}
	if u.Scheme != "https" && u.Scheme != "wss" {
		return "", fmt.Errorf("面板地址仅支持 HTTPS/WSS 加密连接，禁止使用明文 HTTP/WS")
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") || strings.Contains(host, ":") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" || !strings.HasPrefix(u.Host, "[") {
			return "", fmt.Errorf("面板 IPv6 地址格式无效")
		}
	} else {
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return "", fmt.Errorf("面板主机名格式无效")
			}
			for _, r := range label {
				if r != '-' && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
					return "", fmt.Errorf("面板主机名格式无效")
				}
			}
		}
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return "", fmt.Errorf("面板端口应在 1 到 65535 之间")
		}
	}
	return u.Host, nil
}

func sanitizeWebSocketURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}

	q := u.Query()
	if q.Get("secret") != "" {
		q.Set("secret", "***")
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func formatWebSocketDialError(err error, resp *http.Response) string {
	if err == nil {
		return ""
	}
	if resp == nil {
		return err.Error()
	}

	msg := fmt.Sprintf("%s (HTTP %s)", err, resp.Status)
	if resp.Body == nil {
		return msg
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256))
	if readErr != nil {
		return msg
	}
	bodyText := strings.TrimSpace(string(body))
	if bodyText == "" {
		return msg
	}
	return fmt.Sprintf("%s, body=%q", msg, bodyText)
}

func (w *WebSocketReporter) handleConnection() {
	defer func() {
		w.connMutex.Lock()
		if w.conn != nil {
			w.conn.Close()
			w.conn = nil
		}
		w.connected = false
		w.connMutex.Unlock()
		fmt.Printf("🔌 WebSocket连接已关闭\n")
	}()

	w.connMutex.Lock()
	conn := w.conn
	w.connMutex.Unlock()
	w.workers.Add(1)
	go func() {
		defer w.workers.Done()
		w.receiveMessages(conn)
	}()

	w.hostFacts.reset()

	metricTicker := time.NewTicker(w.pingInterval)
	defer metricTicker.Stop()

	pingTicker := time.NewTicker(wsPingInterval)
	defer pingTicker.Stop()

	for {
		select {
		case <-w.ctx.Done():
			return

		case <-pingTicker.C:
			w.connMutex.Lock()
			conn := w.conn
			isConnected := w.connected
			w.connMutex.Unlock()
			if !isConnected || conn == nil {
				return
			}
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(reporterWriteWait)); err != nil {
				fmt.Printf("❌ 发送WebSocket ping失败: %v，准备重连\n", err)
				return
			}

		case <-metricTicker.C:
			w.connMutex.Lock()
			isConnected := w.connected
			w.connMutex.Unlock()

			if !isConnected {
				return
			}

			sysInfo := w.collectSystemInfo()
			sysInfo.Host = w.hostFacts.next(time.Now())
			if err := w.sendSystemInfo(sysInfo); err != nil {
				fmt.Printf("❌ 发送系统信息失败: %v，准备重连\n", err)
				return
			}
		}
	}
}

var lastNetBytesReceived uint64
var lastNetBytesTransmitted uint64
var lastNetTime int64

var connInfoCached ConnectionInfo
var connInfoCachedAt int64
var connInfoCachedMu sync.Mutex

func (w *WebSocketReporter) collectSystemInfo() SystemInfo {
	networkStats := getNetworkStats()
	cpuInfo := getCPUInfo()
	memoryInfo := getMemoryInfo()
	diskInfo := getDiskInfo()
	loadInfo := getLoadInfo()
	connInfo := getConnectionInfo()
	swapUsed, swapTotal := getSwapInfo()

	now := time.Now().UnixMilli()
	var netInSpeed, netOutSpeed int64
	if lastNetTime > 0 {
		deltaMs := now - lastNetTime
		if deltaMs > 0 {
			netInSpeed = int64(float64(networkStats.BytesRecvDelta) * 1000 / float64(deltaMs))
			netOutSpeed = int64(float64(networkStats.BytesSentDelta) * 1000 / float64(deltaMs))
		}
	}
	lastNetBytesReceived = networkStats.BytesReceived
	lastNetBytesTransmitted = networkStats.BytesTransmitted
	lastNetTime = now

	update, _ := updater.Query(ServiceStateDir, w.version, InContainer(), "AgentUpdateStatus", nil)
	return SystemInfo{
		AgentUpdate:      &update,
		Uptime:           getUptime(),
		BytesReceived:    networkStats.BytesReceived,
		BytesTransmitted: networkStats.BytesTransmitted,
		CPUUsage:         cpuInfo.Usage,
		MemoryUsage:      memoryInfo.Usage,
		DiskUsage:        diskInfo.Usage,
		Load1:            loadInfo.Load1,
		Load5:            loadInfo.Load5,
		Load15:           loadInfo.Load15,
		TCPConns:         connInfo.TCPConns,
		UDPConns:         connInfo.UDPConns,
		NetInSpeed:       netInSpeed,
		NetOutSpeed:      netOutSpeed,
		CPUCores:         cpuInfo.Cores,
		MemUsed:          memoryInfo.Used,
		MemTotal:         memoryInfo.Total,
		DiskUsed:         diskInfo.Used,
		DiskTotal:        diskInfo.Total,
		SwapUsed:         swapUsed,
		SwapTotal:        swapTotal,
		ProcessCount:     getProcessCount(),
	}
}

func (w *WebSocketReporter) encryptPayload(jsonData []byte) ([]byte, error) {
	if w.aesCrypto == nil {
		return nil, fmt.Errorf("AES 加密器未初始化，拒绝明文发送")
	}

	encryptedData, err := w.aesCrypto.Encrypt(jsonData)
	if err != nil {
		return nil, fmt.Errorf("加密消息失败: %w", err)
	}

	encryptedMessage := map[string]interface{}{
		"encrypted": true,
		"data":      encryptedData,
		"timestamp": time.Now().Unix(),
	}
	messageData, err := json.Marshal(encryptedMessage)
	if err != nil {
		return nil, fmt.Errorf("序列化加密消息失败: %w", err)
	}
	return messageData, nil
}

type metricEnvelope struct {
	Type string     `json:"type"`
	Data SystemInfo `json:"data"`
}

func (w *WebSocketReporter) sendSystemInfo(sysInfo SystemInfo) error {
	w.connMutex.Lock()
	defer w.connMutex.Unlock()

	if w.conn == nil || !w.connected {
		return fmt.Errorf("连接未建立")
	}

	envelope := metricEnvelope{Type: "metric", Data: sysInfo}
	jsonData, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("序列化系统信息失败: %v", err)
	}

	messageData, err := w.encryptPayload(jsonData)
	if err != nil {
		return err
	}

	if len(messageData) > 4<<20 {
		return fmt.Errorf("节点指标消息超过 4 MiB")
	}
	w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := w.conn.WriteMessage(websocket.TextMessage, messageData); err != nil {
		w.connected = false
		return fmt.Errorf("写入消息失败: %v", err)
	}

	return nil
}

func (w *WebSocketReporter) receiveMessages(conn *websocket.Conn) {
	if conn == nil {
		return
	}

	for {
		select {
		case <-w.ctx.Done():
			return
		default:
			messageType, message, err := conn.ReadMessage()
			if err != nil {
				if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
					fmt.Printf("❌ WebSocket读取消息错误: %v\n", err)
				}
				w.connMutex.Lock()
				if w.conn == conn {
					w.connected = false
				}
				w.connMutex.Unlock()
				return
			}

			w.handleReceivedMessage(messageType, message)
		}
	}
}

func (w *WebSocketReporter) handleReceivedMessage(messageType int, message []byte) {
	switch messageType {
	case websocket.TextMessage:
		if w.aesCrypto == nil {
			fmt.Printf("❌ 未初始化解密器，拒绝处理消息\n")
			return
		}
		var encryptedWrapper struct {
			Encrypted bool   `json:"encrypted"`
			Data      string `json:"data"`
			Timestamp int64  `json:"timestamp"`
		}
		if err := json.Unmarshal(message, &encryptedWrapper); err != nil || !encryptedWrapper.Encrypted || strings.TrimSpace(encryptedWrapper.Data) == "" {
			fmt.Printf("❌ 拒绝未加密的控制消息\n")
			return
		}
		decryptedData, err := w.aesCrypto.Decrypt(encryptedWrapper.Data)
		if err != nil {
			fmt.Printf("❌ 解密失败: %v\n", err)
			w.sendErrorResponse("DecryptError", fmt.Sprintf("解密失败: %v", err))
			return
		}
		message = decryptedData

		var compressedMsg struct {
			Type       string          `json:"type"`
			Compressed bool            `json:"compressed"`
			Data       json.RawMessage `json:"data"`
			RequestId  string          `json:"requestId,omitempty"`
			TimeoutMS  int64           `json:"timeoutMs,omitempty"`
		}

		if err := json.Unmarshal(message, &compressedMsg); err == nil && compressedMsg.Compressed {
			fmt.Printf("📥 收到压缩消息，正在解压...\n")
			gzipReader, err := gzip.NewReader(bytes.NewReader(compressedMsg.Data))
			if err != nil {
				fmt.Printf("❌ 创建解压读取器失败: %v\n", err)
				w.sendErrorResponse("DecompressError", fmt.Sprintf("解压失败: %v", err))
				return
			}
			defer gzipReader.Close()

			decompressedData, err := io.ReadAll(io.LimitReader(gzipReader, maxDecompressedMessageBytes+1))
			if err != nil {
				fmt.Printf("❌ 解压数据失败: %v\n", err)
				w.sendErrorResponse("DecompressError", fmt.Sprintf("解压失败: %v", err))
				return
			}
			if len(decompressedData) > maxDecompressedMessageBytes {
				fmt.Printf("❌ 解压后的消息超过大小限制\n")
				w.sendErrorResponse("DecompressError", "解压后的消息过大")
				return
			}

			message = decompressedData

			var cmdMsg CommandMessage
			cmdMsg.Type = compressedMsg.Type
			cmdMsg.RequestId = compressedMsg.RequestId
			cmdMsg.TimeoutMS = compressedMsg.TimeoutMS
			if err := json.Unmarshal(message, &cmdMsg.Data); err != nil {
				fmt.Printf("❌ 解析解压后的命令数据失败: %v\n", err)
				w.sendErrorResponse("ParseError", fmt.Sprintf("解析命令失败: %v", err))
				return
			}

			if cmdMsg.Type != "call" {
				w.dispatchCommand(cmdMsg)
			}
		} else {
			var cmdMsg CommandMessage
			if err := json.Unmarshal(message, &cmdMsg); err != nil {
				fmt.Printf("❌ 解析命令消息失败: %v\n", err)
				w.sendErrorResponse("ParseError", fmt.Sprintf("解析命令失败: %v", err))
				return
			}
			if cmdMsg.Type != "call" {
				w.dispatchCommand(cmdMsg)
			}
		}

	default:
		fmt.Printf("📨 收到未知类型消息: %d\n", messageType)
	}
}

func (w *WebSocketReporter) dispatchCommand(cmd CommandMessage) {
	if cmd.Type == "TcpPing" {
		w.enqueueTCPPing(cmd)
		return
	}

	select {
	case w.readCommandSem <- struct{}{}:
		go func() {
			defer func() { <-w.readCommandSem }()
			w.routeCommandSafely(w.ctx, cmd)
		}()
	case <-w.ctx.Done():
		w.sendCommandFailure(cmd, "Agent is shutting down")
	default:
		w.sendCommandFailure(cmd, "命令并发过多，请稍后重试")
	}
}

func (w *WebSocketReporter) routeCommandSafely(ctx context.Context, cmd CommandMessage) {
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Printf("❌ 命令处理 panic: type=%s requestId=%s panic=%v\n%s", cmd.Type, cmd.RequestId, recovered, debug.Stack())
			w.sendCommandFailure(cmd, fmt.Sprintf("命令处理异常: %v", recovered))
		}
	}()
	w.routeCommand(ctx, cmd)
}

func (w *WebSocketReporter) sendCommandFailure(cmd CommandMessage, message string) {
	w.sendResponse(CommandResponse{
		Type:      commandResponseType(cmd.Type),
		Success:   false,
		Message:   message,
		RequestId: cmd.RequestId,
	})
}

func commandResponseType(commandType string) string {
	commandType = strings.TrimSpace(commandType)
	if commandType == "" {
		return "UnknownCommandResponse"
	}
	return commandType + "Response"
}

func (w *WebSocketReporter) routeCommand(ctx context.Context, cmd CommandMessage) {
	fmt.Printf("🔔 收到命令: type=%s requestId=%s\n", cmd.Type, cmd.RequestId)
	var err error
	var response CommandResponse
	response.RequestId = cmd.RequestId

	switch cmd.Type {
	case "TcpPing":
		response.Type = "TcpPingResponse"
		var tcpPingResult TcpPingResponse
		tcpPingResult, err = w.handleTcpPing(ctx, cmd.Data)
		response.Data = tcpPingResult

	case "UninstallAgent":
		err = w.handleUninstallAgent()
		response.Type = "UninstallAgentResponse"

	case "AgentUpdateStatus", "AgentUpdate", "AgentUpdateConfirm":
		response.Type = cmd.Type + "Response"
		response.Data, err = updater.Query(ServiceStateDir, w.version, InContainer(), cmd.Type, cmd.Data)

	case "KernelApply", "KernelControl", "KernelStatus", "KernelReceiptAck":
		response.Type = cmd.Type + "Response"
		response.Data, err = handleKernelCommand(cmd.Type, cmd.Data)

	default:
		err = fmt.Errorf("未知命令类型: %s", cmd.Type)
		response.Type = "UnknownCommandResponse"
	}

	if err != nil {
		response.Success = false
		response.Message = err.Error()
		fmt.Printf("❌ 命令执行失败: type=%s requestId=%s err=%v\n", cmd.Type, cmd.RequestId, err)
	} else {
		response.Success = true
		response.Message = "OK"
		fmt.Printf("✅ 命令执行完成: type=%s requestId=%s\n", cmd.Type, cmd.RequestId)
	}

	w.sendResponse(response)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func agentRestartCommand(script string) *exec.Cmd {
	if _, err := os.Stat("/etc/alpine-release"); err == nil {
		return exec.Command("sh", "-c", "nohup sh -c "+shellQuote(script)+" </dev/null >/dev/null 2>&1 &")
	}
	return exec.Command("systemd-run", "--quiet", "/bin/sh", "-c", script)
}

func (w *WebSocketReporter) encodeResponse(response CommandResponse) ([]byte, error) {
	raw, err := json.Marshal(response)
	if err != nil {
		return nil, err
	}
	encoded, err := w.encryptPayload(raw)
	if err != nil || len(encoded) <= wsMaxReadBytes {
		return encoded, err
	}
	// Report an explicit failure on the same request rather than sending
	// an unreadable partial snapshot or waiting for the panel to time out.
	failure, err := json.Marshal(CommandResponse{Type: response.Type, RequestId: response.RequestId, Message: "节点响应加密后超过 16 MiB"})
	if err != nil {
		return nil, err
	}
	encoded, err = w.encryptPayload(failure)
	if len(encoded) > wsMaxReadBytes {
		return nil, fmt.Errorf("响应标识过长")
	}
	return encoded, err
}

func (w *WebSocketReporter) sendResponse(response CommandResponse) {
	w.connMutex.Lock()
	defer w.connMutex.Unlock()

	if w.conn == nil || !w.connected {
		fmt.Printf("❌ 无法发送响应：连接未建立\n")
		return
	}

	messageData, err := w.encodeResponse(response)
	if err != nil {
		fmt.Printf("❌ 编码响应失败: %v\n", err)
		return
	}

	timeout := 5 * time.Second
	if len(messageData) > 1024*1024 {
		timeout = 30 * time.Second
	}

	w.conn.SetWriteDeadline(time.Now().Add(timeout))
	// The client writer fragments large replies into masked continuation
	// frames. The panel reads and authenticates the complete snapshot once.
	if err := w.conn.WriteMessage(websocket.TextMessage, messageData); err != nil {
		fmt.Printf("❌ 发送响应失败: %v\n", err)
		w.connected = false
	}
}

func (w *WebSocketReporter) sendErrorResponse(responseType, message string) {
	w.sendResponse(CommandResponse{
		Type:    responseType,
		Success: false,
		Message: message,
	})
}

func getUptime() uint64 {
	uptime, err := host.Uptime()
	if err != nil {
		return 0
	}
	return uptime
}

var virtualInterfacePrefixes = []string{
	"lo", "docker", "veth", "br-", "virbr", "vnet", "cni", "flannel", "cali",
	"cilium", "vxlan", "kube", "podman", "lxcbr", "lxdbr", "tun", "tap", "wg",
	"warp", "tailscale", "zt", "ifb", "dummy", "teql", "sit", "ip6tnl", "gre",
	"erspan", "ipip", "nlmon",
}

func virtualInterface(name string) bool {
	for _, p := range virtualInterfacePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func getNetworkStats() NetworkStats {
	var stats NetworkStats

	ioCounters, err := psnet.IOCounters(true)
	if err != nil {
		fmt.Printf("获取网络统计失败: %v\n", err)
		return stats
	}

	for _, io := range ioCounters {
		if virtualInterface(io.Name) {
			continue
		}
		stats.BytesReceived += io.BytesRecv
		stats.BytesTransmitted += io.BytesSent
	}

	if lastNetBytesReceived > 0 && stats.BytesReceived >= lastNetBytesReceived {
		stats.BytesRecvDelta = stats.BytesReceived - lastNetBytesReceived
	}
	if lastNetBytesTransmitted > 0 && stats.BytesTransmitted >= lastNetBytesTransmitted {
		stats.BytesSentDelta = stats.BytesTransmitted - lastNetBytesTransmitted
	}

	return stats
}

func getCPUInfo() CPUInfo {
	var cpuInfo CPUInfo
	percentages, err := cpu.Percent(0, false)
	if err == nil && len(percentages) > 0 {
		cpuInfo.Usage = percentages[0]
	}
	cpuInfo.Cores = cpuCores()
	return cpuInfo
}

var (
	cpuCoresOnce  sync.Once
	cpuCoresValue int
)

func cpuCores() int {
	cpuCoresOnce.Do(func() {
		if n, err := cpu.Counts(true); err == nil && n > 0 {
			cpuCoresValue = n
			return
		}
		cpuCoresValue = runtime.NumCPU()
	})
	return cpuCoresValue
}

func getMemoryInfo() MemoryInfo {
	var memInfo MemoryInfo
	vmStat, err := mem.VirtualMemory()
	if err != nil {
		return memInfo
	}
	memInfo.Usage = vmStat.UsedPercent
	memInfo.Used = vmStat.Used
	memInfo.Total = vmStat.Total
	return memInfo
}

func getDiskInfo() DiskInfo {
	var diskInfo DiskInfo
	usage, err := disk.Usage("/")
	if err != nil {
		return diskInfo
	}
	diskInfo.Usage = usage.UsedPercent
	diskInfo.Used = usage.Used
	diskInfo.Total = usage.Total
	return diskInfo
}

func getLoadInfo() LoadInfo {
	var loadInfo LoadInfo
	avg, err := load.Avg()
	if err != nil {
		return loadInfo
	}
	loadInfo.Load1 = avg.Load1
	loadInfo.Load5 = avg.Load5
	loadInfo.Load15 = avg.Load15
	return loadInfo
}

func getConnectionInfo() ConnectionInfo {
	now := time.Now().UnixMilli()
	const refreshEveryMs = int64((15 * time.Second) / time.Millisecond)

	connInfoCachedMu.Lock()
	if connInfoCachedAt > 0 && now-connInfoCachedAt < refreshEveryMs {
		v := connInfoCached
		connInfoCachedMu.Unlock()
		return v
	}
	connInfoCachedMu.Unlock()

	var connInfo ConnectionInfo
	connStats, err := psnet.Connections("tcp")
	if err == nil {
		connInfo.TCPConns = int64(len(connStats))
	}
	udpStats, err := psnet.Connections("udp")
	if err == nil {
		connInfo.UDPConns = int64(len(udpStats))
	}

	connInfoCachedMu.Lock()
	connInfoCached = connInfo
	connInfoCachedAt = now
	connInfoCachedMu.Unlock()

	return connInfo
}

func (w *WebSocketReporter) handleTcpPing(ctx context.Context, data interface{}) (TcpPingResponse, error) {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return TcpPingResponse{}, fmt.Errorf("序列化TCP ping数据失败: %v", err)
	}

	var req TcpPingRequest
	if err := json.Unmarshal(jsonData, &req); err != nil {
		return TcpPingResponse{}, fmt.Errorf("解析TCP ping请求失败: %v", err)
	}

	if net.ParseIP(req.IP) == nil && !isValidHostname(req.IP) {
		return TcpPingResponse{
			IP:           req.IP,
			Port:         req.Port,
			Success:      false,
			ErrorMessage: "无效的IP地址或主机名",
			RequestId:    req.RequestId,
		}, nil
	}

	if req.Port <= 0 || req.Port > 65535 {
		return TcpPingResponse{
			IP:           req.IP,
			Port:         req.Port,
			Success:      false,
			ErrorMessage: "无效的端口号，范围应为1-65535",
			RequestId:    req.RequestId,
		}, nil
	}

	if req.Count <= 0 {
		req.Count = 4
	}
	if req.Count > maxTCPPingCount {
		req.Count = maxTCPPingCount
	}
	if req.Timeout <= 0 {
		req.Timeout = 5000
	}
	if req.Timeout > maxTCPPingTimeoutMS {
		req.Timeout = maxTCPPingTimeoutMS
	}

	avgTime, packetLoss, err := tcpPingHost(ctx, req.IP, req.Port, req.Count, req.Timeout)
	if err != nil && ctx.Err() != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return TcpPingResponse{}, fmt.Errorf("TCP探测执行超时（含排队等待）")
		}
		return TcpPingResponse{}, fmt.Errorf("TCP探测已取消")
	}

	response := TcpPingResponse{
		IP:        req.IP,
		Port:      req.Port,
		RequestId: req.RequestId,
	}

	if err != nil {
		response.Success = false
		response.ErrorMessage = err.Error()
	} else {
		response.Success = true
		response.AverageTime = avgTime
		response.PacketLoss = packetLoss
	}

	return response, nil
}

func tcpPingHost(ctx context.Context, ip string, port int, count int, timeoutMs int) (float64, float64, error) {
	var totalTime float64
	var successCount int

	timeout := time.Duration(timeoutMs) * time.Millisecond
	target := net.JoinHostPort(ip, fmt.Sprintf("%d", port))

	if net.ParseIP(ip) == nil {
		addrs, err := net.DefaultResolver.LookupHost(ctx, ip)
		if err != nil {
			return 0, 100.0, fmt.Errorf("DNS解析失败: %v", err)
		}
		if len(addrs) == 0 {
			return 0, 100.0, fmt.Errorf("DNS解析未返回任何IP地址")
		}
		target = net.JoinHostPort(addrs[0], fmt.Sprintf("%d", port))
	}

	attempts := 0
	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		dialer := net.Dialer{Timeout: timeout}
		conn, err := dialer.DialContext(ctx, "tcp", target)
		elapsed := time.Since(start)
		if err != nil && ctx.Err() != nil {
			break
		}
		attempts++
		if err == nil {
			conn.Close()
			totalTime += elapsed.Seconds() * 1000
			successCount++
		}
		if i < count-1 {
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
		}
	}

	if successCount == 0 {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		return 0, 100.0, fmt.Errorf("所有TCP连接尝试都失败")
	}

	avgTime := totalTime / float64(successCount)
	packetLoss := float64(attempts-successCount) / float64(attempts) * 100
	return avgTime, packetLoss, nil
}

func isValidHostname(hostname string) bool {
	if len(hostname) == 0 || len(hostname) > 253 {
		return false
	}
	for _, r := range hostname {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '.') {
			return false
		}
	}
	return true
}
