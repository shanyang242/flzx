package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-backend/internal/http/response"
)

var (
	errDiagnosisClient            = errors.New("diagnosis client error")
	errDiagnosisRateLimited       = errors.New("诊断任务过多，请等待当前诊断完成")
	errDiagnosisStreamUnsupported = errors.New("当前服务不支持流式响应")
)

type diagnosisClientError struct {
	msg string
}

func (e diagnosisClientError) Error() string { return e.msg }
func (e diagnosisClientError) Unwrap() error { return errDiagnosisClient }

func newDiagnosisClientError(msg string) error {
	return diagnosisClientError{msg: msg}
}

type preparedForwardDiagnosis struct {
	forwardName string
	workItems   []diagnosisWorkItem
	release     func()
}

type preparedTunnelDiagnosis struct {
	tunnelName string
	tunnelType string
	workItems  []diagnosisWorkItem
	release    func()
}

type diagnosisTarget struct {
	Address string
	IP      string
	Port    int
}

type diagnosisWorkItem struct {
	fromNodeID  int64
	targetIP    string
	targetPort  int
	description string
	metadata    map[string]interface{}
}

type diagnosisExecOptions struct {
	commandTimeout time.Duration
	pingTimeoutMS  int
	pingCount      int
	timeoutMessage string
}

type diagnosisProgress struct {
	Total     int `json:"total"`
	Completed int `json:"completed"`
	Success   int `json:"success"`
	Failed    int `json:"failed"`
}

type diagnosisItemEmitter func(index int, item map[string]interface{}, progress diagnosisProgress)

func (h *Handler) buildDiagnosisStreamStartItems(workItems []diagnosisWorkItem) []map[string]interface{} {
	if len(workItems) == 0 {
		return []map[string]interface{}{}
	}

	nodeCache := map[int64]*nodeRecord{}
	items := make([]map[string]interface{}, 0, len(workItems))
	for _, workItem := range workItems {
		targetIP := strings.TrimSpace(workItem.targetIP)
		targetPort := workItem.targetPort
		if targetPort <= 0 {
			targetPort = 443
		}

		nodeName := fmt.Sprintf("node_%d", workItem.fromNodeID)
		if node, err := h.cachedNode(nodeCache, workItem.fromNodeID); err == nil && strings.TrimSpace(node.Name) != "" {
			nodeName = node.Name
		}

		item := map[string]interface{}{
			"success":     false,
			"diagnosing":  true,
			"description": workItem.description,
			"nodeName":    nodeName,
			"nodeId":      strconv.FormatInt(workItem.fromNodeID, 10),
			"targetIp":    targetIP,
			"targetPort":  targetPort,
			"message":     "诊断中...",
		}
		for key, value := range workItem.metadata {
			item[key] = value
		}
		items = append(items, item)
	}

	return items
}

const (
	diagnosisMaxConcurrency          = 8
	maxConcurrentDiagnosisPerUser    = 2
	maxConcurrentDiagnosisAdmin      = 4
	defaultTunnelDiagnosisTargetHost = "www.bing.com"
	defaultTunnelDiagnosisTargetPort = 443
)

func (h *Handler) acquireDiagnosisSlot(userID int64, roleID int) bool {
	if h == nil {
		return true
	}
	limit := maxConcurrentDiagnosisPerUser
	if roleID == 0 {
		limit = maxConcurrentDiagnosisAdmin
	}
	h.diagnosisLimiterMu.Lock()
	defer h.diagnosisLimiterMu.Unlock()
	if h.diagnosisInFlight == nil {
		h.diagnosisInFlight = make(map[int64]int)
	}
	if h.diagnosisInFlight[userID] >= limit {
		return false
	}
	h.diagnosisInFlight[userID]++
	return true
}

func (h *Handler) releaseDiagnosisSlot(userID int64) {
	if h == nil {
		return
	}
	h.diagnosisLimiterMu.Lock()
	defer h.diagnosisLimiterMu.Unlock()
	if h.diagnosisInFlight == nil {
		return
	}
	if h.diagnosisInFlight[userID] <= 1 {
		delete(h.diagnosisInFlight, userID)
	} else {
		h.diagnosisInFlight[userID]--
	}
}

func (h *Handler) acquireDiagnosisLease(userID int64, roleID int) (func(), error) {
	if !h.acquireDiagnosisSlot(userID, roleID) {
		return nil, errDiagnosisRateLimited
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			h.releaseDiagnosisSlot(userID)
		})
	}, nil
}

func writeDiagnosisError(w http.ResponseWriter, op string, err error) {
	switch {
	case errors.Is(err, errDiagnosisRateLimited):
		response.WriteJSON(w, response.Err(429, errDiagnosisRateLimited.Error()))
	case errors.Is(err, errForwardNotFound):
		response.WriteJSON(w, response.ErrDefault("转发不存在"))
	case errors.Is(err, errTunnelNotFound):
		response.WriteJSON(w, response.ErrDefault("隧道不存在"))
	case errors.Is(err, errDiagnosisClient),
		errors.Is(err, errForwardActionDenied),
		errors.Is(err, errForwardRuntimeInvalid),
		errors.Is(err, errDiagnosisStreamUnsupported):
		response.WriteJSON(w, response.ErrDefault(err.Error()))
	default:
		writeInternalError(w, op, err)
	}
}

func (h *Handler) prepareForwardDiagnosisRequest(r *http.Request, forwardID int64) (*preparedForwardDiagnosis, error) {
	forward, actorUserID, actorRole, err := h.resolveForwardAccess(r, forwardID)
	if err != nil {
		return nil, err
	}
	if actorRole != 0 {
		tunnel, tErr := h.getTunnelRecord(forward.TunnelID)
		if tErr != nil {
			return nil, tErr
		}
		if tunnel.Status != 1 {
			return nil, newDiagnosisClientError("隧道已禁用，无法诊断转发")
		}
		if qErr := h.checkUserForwardActionAllowed(actorUserID, actorRole, forward.TunnelID, "诊断"); qErr != nil {
			return nil, qErr
		}
	}
	release, err := h.acquireDiagnosisLease(actorUserID, actorRole)
	if err != nil {
		return nil, err
	}

	forwardName, workItems, err := h.prepareForwardDiagnosis(forward)
	if err != nil {
		release()
		return nil, err
	}
	return &preparedForwardDiagnosis{
		forwardName: forwardName,
		workItems:   workItems,
		release:     release,
	}, nil
}

func (h *Handler) prepareTunnelDiagnosisRequest(r *http.Request, tunnelID int64) (*preparedTunnelDiagnosis, error) {
	actorUserID, actorRole, err := userRoleFromRequest(r)
	if err != nil {
		return nil, err
	}
	release, err := h.acquireDiagnosisLease(actorUserID, actorRole)
	if err != nil {
		return nil, err
	}

	tunnelName, tunnelType, workItems, err := h.prepareTunnelDiagnosis(tunnelID)
	if err != nil {
		release()
		return nil, err
	}
	return &preparedTunnelDiagnosis{
		tunnelName: tunnelName,
		tunnelType: tunnelType,
		workItems:  workItems,
		release:    release,
	}, nil
}

func (h *Handler) prepareForwardDiagnosis(forward *forwardRecord) (string, []diagnosisWorkItem, error) {
	if forward == nil {
		return "", nil, errForwardNotFound
	}
	forward, err := h.prepareForwardForRuntime(forward)
	if err != nil {
		return "", nil, err
	}
	targets, err := resolveDiagnosisTargets(forward.RemoteAddr)
	if err != nil {
		return "", nil, err
	}

	if _, err := h.getTunnelRecord(forward.TunnelID); err != nil {
		return "", nil, err
	}

	chainRows, err := h.listChainNodesForTunnel(forward.TunnelID)
	if err != nil {
		return "", nil, err
	}
	inNodes := entryChainNodes(chainRows)
	if len(inNodes) == 0 {
		return "", nil, newDiagnosisClientError("隧道配置不完整")
	}

	workItems := make([]diagnosisWorkItem, 0, len(inNodes)*len(targets))
	for _, inNode := range inNodes {
		for _, target := range targets {
			description := fmt.Sprintf("入口(%s)->目标(%s)", inNode.NodeName, target.Address)
			workItems = append(workItems, diagnosisWorkItem{
				fromNodeID:  inNode.NodeID,
				targetIP:    target.IP,
				targetPort:  target.Port,
				description: description,
				metadata: map[string]interface{}{
					"fromChainType": 1,
				},
			})
		}
	}

	return forward.Name, workItems, nil
}

func (h *Handler) prepareTunnelDiagnosis(tunnelID int64) (string, string, []diagnosisWorkItem, error) {
	if _, err := h.getTunnelRecord(tunnelID); err != nil {
		return "", "", nil, err
	}

	tunnelName, err := h.repo.GetTunnelName(tunnelID)
	if err != nil {
		return "", "", nil, err
	}
	if tunnelName == "" {
		return "", "", nil, errTunnelNotFound
	}

	chainRows, err := h.listChainNodesForTunnel(tunnelID)
	if err != nil {
		return "", "", nil, err
	}
	inNodes := entryChainNodes(chainRows)
	if len(inNodes) == 0 {
		return "", "", nil, newDiagnosisClientError("隧道配置不完整")
	}

	workItems := make([]diagnosisWorkItem, 0, len(inNodes))
	for _, inNode := range inNodes {
		description := fmt.Sprintf("入口(%s)->外网", inNode.NodeName)
		workItems = append(workItems, diagnosisWorkItem{
			fromNodeID:  inNode.NodeID,
			targetIP:    defaultTunnelDiagnosisTargetHost,
			targetPort:  defaultTunnelDiagnosisTargetPort,
			description: description,
			metadata: map[string]interface{}{
				"fromChainType": 1,
			},
		})
	}

	return tunnelName, "端口转发", workItems, nil
}

func entryChainNodes(rows []chainNodeRecord) []chainNodeRecord {
	inNodes := make([]chainNodeRecord, 0, len(rows))
	for _, row := range rows {
		if row.ChainType == 1 {
			inNodes = append(inNodes, row)
		}
	}
	return inNodes
}

func resolveDiagnosisTargets(remoteAddr string) ([]diagnosisTarget, error) {
	rawTargets := splitRemoteTargets(remoteAddr)
	if len(rawTargets) == 0 {
		return nil, newDiagnosisClientError("目标地址不能为空")
	}
	if len(rawTargets) > maxForwardResolvedIPs {
		return nil, newDiagnosisClientError(fmt.Sprintf("目标地址数量超过上限 (%d)", maxForwardResolvedIPs))
	}

	targets := make([]diagnosisTarget, 0, len(rawTargets))
	for _, raw := range rawTargets {
		ip, port, err := parseTargetAddress(raw)
		if err != nil {
			continue
		}
		targets = append(targets, diagnosisTarget{Address: raw, IP: ip, Port: port})
	}
	if len(targets) == 0 {
		return nil, newDiagnosisClientError("目标地址格式错误")
	}
	return targets, nil
}

func diagnosisContextMessage(ctx context.Context) string {
	if ctx == nil {
		return diagnosisRequestTimeoutMsg
	}
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return diagnosisRequestTimeoutMsg
	case context.Canceled:
		return "诊断已取消"
	default:
		return diagnosisRequestTimeoutMsg
	}
}

func diagnosisExecOptionsFromContext(ctx context.Context) diagnosisExecOptions {
	timeout := diagnosisCommandTimeout
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				remaining = 100 * time.Millisecond
			}
			if remaining < timeout {
				timeout = remaining
			}
		}
	}
	if timeout <= 0 {
		timeout = 100 * time.Millisecond
	}
	pingTimeoutMS := int(timeout / time.Millisecond)
	if pingTimeoutMS <= 0 {
		pingTimeoutMS = 100
	}
	return diagnosisExecOptions{
		commandTimeout: timeout,
		pingTimeoutMS:  pingTimeoutMS,
		timeoutMessage: diagnosisContextMessage(ctx),
	}
}

func newDiagnosisTimeoutItem(workItem diagnosisWorkItem, message string) map[string]interface{} {
	item := newDiagnosisResultItem(workItem.fromNodeID, workItem.targetIP, workItem.targetPort, workItem.description, workItem.metadata)
	item["success"] = false
	if strings.TrimSpace(message) == "" {
		message = diagnosisCommandTimeoutMsg
	}
	item["message"] = message
	return item
}

func (h *Handler) executeDiagnosisWorkItem(ctx context.Context, workItem diagnosisWorkItem, options diagnosisExecOptions) map[string]interface{} {
	single := make([]map[string]interface{}, 0, 1)
	nodeCache := map[int64]*nodeRecord{}
	h.appendPathDiagnosis(ctx, &single, nodeCache, workItem.fromNodeID, workItem.targetIP, workItem.targetPort, workItem.description, workItem.metadata, options)

	if len(single) == 0 {
		return newDiagnosisTimeoutItem(workItem, "诊断任务未返回结果")
	}
	return single[0]
}

func (h *Handler) runDiagnosisWorkItems(ctx context.Context, workItems []diagnosisWorkItem, emitter diagnosisItemEmitter) []map[string]interface{} {
	if ctx == nil {
		ctx = context.Background()
	}
	results := make([]map[string]interface{}, len(workItems))
	if len(workItems) == 0 {
		return results
	}

	workerLimit := diagnosisMaxConcurrency
	if workerLimit < 1 {
		workerLimit = 1
	}
	if workerLimit > len(workItems) {
		workerLimit = len(workItems)
	}

	type diagnosisWorkResult struct {
		index int
		item  map[string]interface{}
	}

	jobs := make(chan int)
	resultCh := make(chan diagnosisWorkResult, len(workItems))

	var wg sync.WaitGroup
	for i := 0; i < workerLimit; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				select {
				case <-ctx.Done():
					resultCh <- diagnosisWorkResult{index: index, item: newDiagnosisTimeoutItem(workItems[index], diagnosisContextMessage(ctx))}
					continue
				default:
				}
				options := diagnosisExecOptionsFromContext(ctx)
				resultCh <- diagnosisWorkResult{index: index, item: h.executeDiagnosisWorkItem(ctx, workItems[index], options)}
			}
		}()
	}

enqueueLoop:
	for i := 0; i < len(workItems); i++ {
		select {
		case <-ctx.Done():
			message := diagnosisContextMessage(ctx)
			for j := i; j < len(workItems); j++ {
				resultCh <- diagnosisWorkResult{index: j, item: newDiagnosisTimeoutItem(workItems[j], message)}
			}
			break enqueueLoop
		case jobs <- i:
		}
	}
	close(jobs)
	go func() {
		wg.Wait()
		close(resultCh)
	}()

	progress := diagnosisProgress{Total: len(workItems)}
	for result := range resultCh {
		results[result.index] = result.item
		progress.Completed++
		if asBool(result.item["success"], false) {
			progress.Success++
		} else {
			progress.Failed++
		}
		if emitter != nil {
			emitter(result.index, result.item, progress)
		}
	}

	for i := range results {
		if results[i] == nil {
			results[i] = newDiagnosisTimeoutItem(workItems[i], diagnosisCommandTimeoutMsg)
		}
	}
	return results
}

func (h *Handler) cachedNode(nodeCache map[int64]*nodeRecord, nodeID int64) (*nodeRecord, error) {
	if node, ok := nodeCache[nodeID]; ok {
		return node, nil
	}
	node, err := h.getNodeRecord(nodeID)
	if err != nil {
		return nil, err
	}
	nodeCache[nodeID] = node
	return node, nil
}

func newDiagnosisResultItem(fromNodeID int64, targetIP string, targetPort int, description string, metadata map[string]interface{}) map[string]interface{} {
	item := map[string]interface{}{
		"nodeName":    fmt.Sprintf("node_%d", fromNodeID),
		"nodeId":      strconv.FormatInt(fromNodeID, 10),
		"targetIp":    targetIP,
		"targetPort":  targetPort,
		"description": description,
		"averageTime": 0,
		"packetLoss":  100,
	}
	for k, v := range metadata {
		item[k] = v
	}
	return item
}

func (h *Handler) appendPathDiagnosis(ctx context.Context, results *[]map[string]interface{}, nodeCache map[int64]*nodeRecord, fromNodeID int64, targetIP string, targetPort int, description string, metadata map[string]interface{}, options diagnosisExecOptions) {
	item := newDiagnosisResultItem(fromNodeID, targetIP, targetPort, description, metadata)

	fromNode, err := h.cachedNode(nodeCache, fromNodeID)
	if err != nil {
		item["success"] = false
		if errors.Is(err, errNodeRecordNotFound) {
			item["message"] = err.Error()
		} else {
			log.Printf("internal error (diagnosis.cachedNode): %v", err)
			item["message"] = response.InternalErrorMessage
		}
		*results = append(*results, item)
		return
	}
	item["nodeName"] = fromNode.Name

	pingData, pingErr := h.tcpPingViaNode(ctx, fromNodeID, targetIP, targetPort, options)
	if pingErr != nil {
		item["success"] = false
		item["message"] = pingErr.Error()
		*results = append(*results, item)
		return
	}

	success := asBool(pingData["success"], false)
	item["success"] = success
	item["averageTime"] = asFloat(pingData["averageTime"], 0)
	item["packetLoss"] = asFloat(pingData["packetLoss"], 100)

	message := strings.TrimSpace(asString(pingData["message"]))
	if success {
		if message == "" {
			message = "连接成功"
		}
	} else {
		if message == "" {
			message = strings.TrimSpace(asString(pingData["errorMessage"]))
		}
		if message == "" {
			message = "连接失败"
		}
	}
	item["message"] = message
	*results = append(*results, item)
}

func (h *Handler) listChainNodesForTunnel(tunnelID int64) ([]chainNodeRecord, error) {
	return h.repo.ListChainNodesForTunnel(tunnelID)
}

func (h *Handler) tcpPingViaNode(ctx context.Context, nodeID int64, ip string, port int, options diagnosisExecOptions) (map[string]interface{}, error) {
	if options.commandTimeout <= 0 {
		options.commandTimeout = diagnosisCommandTimeout
	}
	if options.pingTimeoutMS <= 0 {
		options.pingTimeoutMS = int(diagnosisCommandTimeout / time.Millisecond)
	}
	pingCount := options.pingCount
	if pingCount <= 0 {
		pingCount = 4
	}
	res, err := h.sendNodeCommandWithContext(ctx, nodeID, "TcpPing", map[string]interface{}{
		"ip":      ip,
		"port":    port,
		"count":   pingCount,
		"timeout": options.pingTimeoutMS,
	}, options.commandTimeout, false)
	if err != nil {
		return nil, err
	}
	if res.Data == nil {
		return nil, errors.New("服务器未返回诊断数据")
	}
	return res.Data, nil
}

func splitRemoteTargets(remoteAddr string) []string {
	parts := strings.Split(remoteAddr, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, processServerAddress(part))
	}
	return out
}

func parseTargetAddress(addr string) (string, int, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", 0, errors.New("empty address")
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		idx := strings.LastIndex(addr, ":")
		if idx <= 0 || idx >= len(addr)-1 {
			return "", 0, err
		}
		host = strings.TrimSpace(addr[:idx])
		portStr = strings.TrimSpace(addr[idx+1:])
	}
	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, errors.New("invalid port")
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return "", 0, errors.New("invalid host")
	}
	return host, port, nil
}
