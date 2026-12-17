package handler

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/http/response"
)

type batchFailureDetail struct {
	ID     int64  `json:"id"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason"`
}

type batchOperationResult struct {
	SuccessCount int                  `json:"successCount"`
	FailCount    int                  `json:"failCount"`
	Failures     []batchFailureDetail `json:"failures,omitempty"`
	PendingCount int                  `json:"pendingCount,omitempty"`
	Warnings     []string             `json:"warnings,omitempty"`
}

// A rule may have multiple offline entries. Count the rule once and keep
// the node warnings separate from hard failures.
func (r *batchOperationResult) recordDeployment(id int64, name string, warnings []string, err error) {
	switch {
	case err != nil:
		r.FailCount++
		r.Failures = appendBatchFailure(r.Failures, id, name, err)
	case len(warnings) > 0:
		r.PendingCount++
		for _, message := range warnings {
			r.Warnings = append(r.Warnings, fmt.Sprintf("#%d %s", id, message))
		}
	default:
		r.SuccessCount++
	}
}

func appendBatchFailure(failures []batchFailureDetail, id int64, name string, err error) []batchFailureDetail {
	reason := normalizeBatchFailureReason(errString(err))
	if reason == "" {
		reason = "未知错误"
	}
	return append(failures, batchFailureDetail{
		ID:     id,
		Name:   strings.TrimSpace(name),
		Reason: reason,
	})
}

func appendBatchFailureReason(failures []batchFailureDetail, id int64, name, reason string) []batchFailureDetail {
	normalized := normalizeBatchFailureReason(reason)
	if normalized == "" {
		normalized = "未知错误"
	}
	return append(failures, batchFailureDetail{
		ID:     id,
		Name:   strings.TrimSpace(name),
		Reason: normalized,
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func writeInternalError(w http.ResponseWriter, op string, err error) {
	if err != nil {
		log.Printf("internal error (%s): %v", op, err)
	}
	response.WriteJSON(w, response.ErrInternal())
}

func normalizeBatchFailureReason(reason string) string {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return ""
	}
	if strings.EqualFold(trimmed, errForwardNotFound.Error()) {
		return "转发不存在"
	}
	return trimmed
}

func asAnySlice(v interface{}) []interface{} {
	if v == nil {
		return nil
	}
	if arr, ok := v.([]interface{}); ok {
		return arr
	}
	return nil
}

func asMapSlice(v interface{}) []map[string]interface{} {
	arr := asAnySlice(v)
	if arr == nil {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(arr))
	for _, it := range arr {
		if m, ok := it.(map[string]interface{}); ok {
			out = append(out, m)
		}
	}
	return out
}

func asString(v interface{}) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return strings.TrimSpace(t.String())
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int, int32, int64:
		return fmt.Sprintf("%v", t)
	default:
		b, _ := json.Marshal(t)
		return strings.Trim(string(b), "\"")
	}
}

func asInt(v interface{}, def int) int {
	s := asString(v)
	if s == "" {
		return def
	}
	i, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return i
}

func asInt64(v interface{}, def int64) int64 {
	s := asString(v)
	if s == "" {
		return def
	}
	i, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return def
	}
	return i
}

func asFloat(v interface{}, def float64) float64 {
	s := asString(v)
	if s == "" {
		return def
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return f
}

func idFromBody(r *http.Request, w http.ResponseWriter) int64 {
	return asInt64FromBodyKey(r, w, "id")
}

func asInt64FromBodyKey(r *http.Request, w http.ResponseWriter, key string) int64 {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return 0
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return 0
	}
	id := asInt64(req[key], 0)
	if id <= 0 {
		response.WriteJSON(w, response.ErrDefault("参数错误"))
		return 0
	}
	return id
}

const (
	maxBatchIDs   = 100
	maxOrderItems = 2000
)

func dedupeBoundedIDs(raw []int64, limit int) ([]int64, error) {
	if limit <= 0 {
		limit = maxBatchIDs
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("单次批量操作最多支持 %d 项", limit)
	}
	seen := make(map[int64]struct{}, len(raw))
	ids := make([]int64, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func validateBatchIDs(raw []int64) ([]int64, error) {
	ids, err := dedupeBoundedIDs(raw, maxBatchIDs)
	if err == nil && len(ids) == 0 {
		return nil, fmt.Errorf("ids不能为空")
	}
	return ids, err
}

func batchIDsFromValues(values any) ([]int64, error) {
	items := asAnySlice(values)
	if len(items) > maxBatchIDs {
		return nil, fmt.Errorf("单次批量操作最多支持 %d 项", maxBatchIDs)
	}
	raw := make([]int64, len(items))
	for i, value := range items {
		raw[i] = asInt64(value, 0)
	}
	return validateBatchIDs(raw)
}

func idsFromBody(r *http.Request, w http.ResponseWriter) []int64 {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return nil
	}
	var req map[string]interface{}
	if err := decodeJSON(r.Body, &req); err != nil {
		response.WriteJSON(w, response.ErrDefault("请求参数错误"))
		return nil
	}
	ids, err := batchIDsFromValues(req["ids"])
	if err != nil {
		response.WriteJSON(w, response.ErrDefault(err.Error()))
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func nullableText(s string) interface{} {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

// End of 9999-12-31 UTC, matching the last date supported by the node form.
const maxNodeExpiryMillis int64 = 253_402_300_799_999

var errInvalidNodeExpiryTime = errors.New("到期时间格式错误或超出范围")

func parseOptionalExpiryTime(req map[string]interface{}, fallback sql.NullInt64) (sql.NullInt64, error) {
	raw, exists := req["expiryTime"]
	if !exists {
		return fallback, nil
	}

	var value string
	switch t := raw.(type) {
	case nil:
		return sql.NullInt64{}, nil
	case json.Number:
		value = t.String()
	case string:
		value = strings.TrimSpace(t)
	default:
		return sql.NullInt64{}, errInvalidNodeExpiryTime
	}

	ms, err := strconv.ParseInt(value, 10, 64)
	if err != nil || ms < 0 || ms > maxNodeExpiryMillis {
		return sql.NullInt64{}, errInvalidNodeExpiryTime
	}
	return sql.NullInt64{Int64: ms, Valid: ms != 0}, nil
}

func defaultString(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf)
}

func asBool(v interface{}, def bool) bool {
	s := strings.TrimSpace(strings.ToLower(asString(v)))
	if s == "" {
		return def
	}
	switch s {
	case "1", "t", "true", "yes", "y":
		return true
	case "0", "f", "false", "no", "n":
		return false
	default:
		return def
	}
}
