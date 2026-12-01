package handler

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/store/repo"
)

type tunnelTrafficDelta struct {
	bytesIn  int64
	bytesOut int64
}

var maxInt64Big = big.NewInt(math.MaxInt64)

// calculateBilledFlow applies the tunnel's billing mode (1 = single-direction 1x,
// 2 = dual-direction 2x) and decimal traffic ratio, matching flux-panel's
// floor(raw * trafficRatio) * flowType settlement with exact decimal arithmetic.
func calculateBilledFlow(rawIn, rawOut int64, tunnelFlow int64, trafficRatio float64) (int64, int64) {
	if rawIn < 0 {
		rawIn = 0
	}
	if rawOut < 0 {
		rawOut = 0
	}
	multiplier := int64(1)
	if tunnelFlow == tunnelFlowBothDirections {
		multiplier = 2
	}
	ratio := trafficRatio
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 {
		ratio = 1.0
	}
	if ratio == 0 {
		return 0, 0
	}
	ratioRat, ok := new(big.Rat).SetString(strconv.FormatFloat(ratio, 'f', -1, 64))
	if !ok || ratioRat.Sign() <= 0 {
		return 0, 0
	}
	multBig := big.NewInt(multiplier)
	scale := func(raw int64) int64 {
		if raw <= 0 {
			return 0
		}
		prod := new(big.Rat).Mul(new(big.Rat).SetInt64(raw), ratioRat)
		floored := new(big.Int).Quo(prod.Num(), prod.Denom())
		if floored.Sign() <= 0 {
			return 0
		}
		billed := new(big.Int).Mul(floored, multBig)
		if billed.Cmp(maxInt64Big) >= 0 {
			return math.MaxInt64
		}
		return billed.Int64()
	}
	return scale(rawIn), scale(rawOut)
}

func collectFlowUploadForwardIDs(items []flowItem) []int64 {
	ids := make([]int64, 0, len(items))
	seen := make(map[int64]struct{}, len(items))
	for _, item := range items {
		forwardID, _, _, ok := parseFlowServiceIDs(strings.TrimSpace(item.N))
		if !ok || forwardID <= 0 {
			continue
		}
		if _, exists := seen[forwardID]; exists {
			continue
		}
		seen[forwardID] = struct{}{}
		ids = append(ids, forwardID)
	}
	return ids
}

type flowUploadBatch struct {
	err            error
	flowDeltas     []repo.FlowUploadCounterDelta
	forwardTraffic map[int64]tunnelTrafficDelta
	orphanServices map[string]struct{}
}

func (h *Handler) buildFlowUploadBatch(items []flowItem, metas map[int64]repo.FlowUploadForwardMeta) flowUploadBatch {
	batch := flowUploadBatch{
		forwardTraffic: make(map[int64]tunnelTrafficDelta),
		orphanServices: make(map[string]struct{}),
	}
	orderedForwardIDs := make([]int64, 0, len(items))
	seenForward := make(map[int64]struct{}, len(items))

	for _, item := range items {
		serviceName := strings.TrimSpace(item.N)
		if serviceName == "" || serviceName == "web_api" {
			continue
		}
		forwardID, _, _, ok := parseFlowServiceIDs(serviceName)
		if !ok {
			continue
		}

		if _, exists := metas[forwardID]; !exists {
			batch.orphanServices[serviceName] = struct{}{}
			continue
		}
		// Local accounting uses database ownership, not foreign IDs embedded in
		// a service name.
		raw := batch.forwardTraffic[forwardID]
		raw.bytesIn += item.D
		raw.bytesOut += item.U
		batch.forwardTraffic[forwardID] = raw
		if _, ok := seenForward[forwardID]; !ok {
			seenForward[forwardID] = struct{}{}
			orderedForwardIDs = append(orderedForwardIDs, forwardID)
		}
	}

	batch.flowDeltas = make([]repo.FlowUploadCounterDelta, 0, len(orderedForwardIDs))
	for _, forwardID := range orderedForwardIDs {
		meta := metas[forwardID]
		raw := batch.forwardTraffic[forwardID]
		billedIn, billedOut := calculateBilledFlow(raw.bytesIn, raw.bytesOut, meta.TunnelFlow, meta.TrafficRatio)
		batch.flowDeltas = append(batch.flowDeltas, repo.FlowUploadCounterDelta{
			ForwardID:    forwardID,
			UserID:       meta.UserID,
			UserTunnelID: meta.UserTunnelID,
			InFlow:       billedIn,
			OutFlow:      billedOut,
		})
	}

	return batch
}

// commitFlowUploadBatch must run inside the caller's accounting transaction.
func (h *Handler) commitFlowUploadBatch(nodeID int64, batch *flowUploadBatch, now time.Time) error {
	if batch.err != nil {
		return batch.err
	}
	return h.repo.ApplyFlowUploadDeltasBatchAt(batch.flowDeltas, now)
}

func (h *Handler) applyFlowUploadBatch(nodeID int64, batch flowUploadBatch, now time.Time) error {
	if h == nil || h.repo == nil {
		return errors.New("repository unavailable")
	}
	err := h.repo.Transaction(func(tx *repo.Repository) error {
		return (&Handler{repo: tx}).commitFlowUploadBatch(nodeID, &batch, now)
	})
	if err != nil {
		return err
	}
	h.enforceFlowUploadBatch(nodeID, batch)
	return nil
}
