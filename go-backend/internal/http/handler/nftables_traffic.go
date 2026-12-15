package handler

import (
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

const (
	counterDirectionToTarget   = "to-target"
	counterDirectionFromTarget = "from-target"
)

type forwardCounterSample struct {
	ForwardID int64
	Protocol  string
	Direction string
	Bytes     uint64
	Packets   uint64
}

type nftTrafficDelta struct {
	ForwardID int64
	BytesIn   int64
	BytesOut  int64
}

type nftCounterStateKey struct {
	forwardID int64
	protocol  string
	direction string
}

// accountForwardCounterSamples turns per-forward byte counters (realm ports)
// into forward traffic, quota usage and flow policies.
// hashes identify each forward's counter generation: a change restarts it.
func (h *Handler) accountForwardCounterSamples(nodeID int64, samples []forwardCounterSample, hashes map[int64]string, now time.Time) {
	seq, err := h.repo.NextCounterSnapshot(nodeID, "forward")
	if err != nil {
		log.Printf("counter sequence failed: %v", err)
		return
	}
	h.accountForwardCounterSamplesOrdered(nodeID, samples, hashes, now, "forward", seq, "")
}

func (h *Handler) accountForwardCounterSamplesOrdered(nodeID int64, samples []forwardCounterSample, hashes map[int64]string, now time.Time, source string, sequence int64, epoch string) {
	var batch flowUploadBatch
	applied, err := h.repo.ApplyCounterSnapshot(nodeID, source, sequence, epoch, func(tx *repo.Repository) error {
		var err error
		batch, err = (&Handler{repo: tx}).accountForwardCounterSamplesTx(nodeID, samples, hashes, now)
		return err
	})
	if err != nil {
		log.Printf("counter accounting failed node_id=%d err=%v", nodeID, err)
		return
	}
	if applied {
		h.enforceFlowUploadBatch(nodeID, batch)
	}
}

func (h *Handler) accountForwardCounterSamplesTx(nodeID int64, samples []forwardCounterSample, hashes map[int64]string, now time.Time) (flowUploadBatch, error) {
	oldStates, err := h.repo.GetNftCounterStatesByNode(nodeID)
	if err != nil {
		log.Printf("forward counter accounting failed op=list_states node_id=%d err=%v", nodeID, err)
		return flowUploadBatch{}, err
	}
	nowMs := now.UnixMilli()
	deltas, newStates := buildNftCounterDeltas(nodeID, samples, oldStates, hashes, nowMs)
	if len(newStates) == 0 {
		if len(deltas) != 0 {
			log.Printf("forward counter accounting skipped suspicious deltas without states node_id=%d deltas=%d", nodeID, len(deltas))
		}
		return flowUploadBatch{}, nil
	}

	var metas map[int64]repo.FlowUploadForwardMeta
	forwardIDs := make([]int64, 0, len(deltas))
	for _, delta := range deltas {
		if delta.ForwardID > 0 {
			forwardIDs = append(forwardIDs, delta.ForwardID)
		}
	}
	if len(deltas) != 0 {
		metas, err = h.repo.GetFlowUploadForwardMetas(forwardIDs)
		if err != nil {
			log.Printf("forward counter accounting failed op=load_flow_metas node_id=%d err=%v", nodeID, err)
			return flowUploadBatch{}, err
		}
		// A deleted rule can remain on the node after a failed cleanup. Keep
		// its baseline for a later retry without blocking unrelated forwards.
		missing := make(map[int64]struct{})
		keptDeltas := deltas[:0]
		for _, delta := range deltas {
			if _, exists := metas[delta.ForwardID]; !exists {
				missing[delta.ForwardID] = struct{}{}
				log.Printf("forward counter accounting skipped state advance op=unusable_flow_meta node_id=%d forward_id=%d", nodeID, delta.ForwardID)
				continue
			}
			keptDeltas = append(keptDeltas, delta)
		}
		deltas = keptDeltas
		keptStates := newStates[:0]
		for _, state := range newStates {
			if _, absent := missing[state.ForwardID]; !absent {
				keptStates = append(keptStates, state)
			}
		}
		newStates = keptStates
		if len(newStates) == 0 {
			return flowUploadBatch{}, nil
		}
	}
	if len(deltas) == 0 {
		if err := h.repo.UpsertNftCounterStates(newStates, nowMs); err != nil {
			log.Printf("forward counter accounting failed op=upsert_states node_id=%d err=%v", nodeID, err)
			return flowUploadBatch{}, err
		}
		return flowUploadBatch{}, nil
	}

	batch := buildNftFlowUploadBatch(deltas, metas)
	if missingForwardID, ok := firstNftBatchMissingDelta(deltas, batch); ok {
		log.Printf("forward counter accounting skipped state advance op=unaccounted_delta node_id=%d forward_id=%d", nodeID, missingForwardID)
		return flowUploadBatch{}, fmt.Errorf("unaccounted counter delta for forward %d", missingForwardID)
	}
	resets, err := h.repo.ApplyTrafficAccounting(batch.flowDeltas, newStates, now)
	if err != nil {
		log.Printf("forward counter accounting failed op=accounting node_id=%d err=%v", nodeID, err)
		return flowUploadBatch{}, err
	}
	batch.resets = resets
	return batch, nil
}

func firstNftBatchMissingDelta(deltas []nftTrafficDelta, batch flowUploadBatch) (int64, bool) {
	flowSeen := make(map[int64]struct{}, len(batch.flowDeltas))
	for _, delta := range batch.flowDeltas {
		flowSeen[delta.ForwardID] = struct{}{}
	}

	expectedRaw := make(map[int64]tunnelTrafficDelta, len(batch.forwardTraffic))
	for _, delta := range deltas {
		if delta.ForwardID <= 0 || (delta.BytesIn == 0 && delta.BytesOut == 0) {
			continue
		}
		if delta.BytesIn < 0 || delta.BytesOut < 0 {
			return delta.ForwardID, true
		}
		raw := expectedRaw[delta.ForwardID]
		if raw.bytesIn > math.MaxInt64-delta.BytesIn || raw.bytesOut > math.MaxInt64-delta.BytesOut {
			return delta.ForwardID, true
		}
		raw.bytesIn += delta.BytesIn
		raw.bytesOut += delta.BytesOut
		expectedRaw[delta.ForwardID] = raw
	}

	for forwardID, expected := range expectedRaw {
		actual, ok := batch.forwardTraffic[forwardID]
		if !ok || actual.bytesIn != expected.bytesIn || actual.bytesOut != expected.bytesOut {
			return forwardID, true
		}
		if expected.bytesIn != 0 || expected.bytesOut != 0 {
			if _, ok := flowSeen[forwardID]; !ok {
				return forwardID, true
			}
		}
	}
	return 0, false
}

func nftCounterKey(forwardID int64, protocol, direction string) nftCounterStateKey {
	return nftCounterStateKey{
		forwardID: forwardID,
		protocol:  strings.ToLower(strings.TrimSpace(protocol)),
		direction: strings.ToLower(strings.TrimSpace(direction)),
	}
}

func buildNftCounterDeltas(nodeID int64, samples []forwardCounterSample, oldStates []model.NftCounterState, hashes map[int64]string, nowMs int64) ([]nftTrafficDelta, []repo.NftCounterStateInput) {
	oldByKey := make(map[nftCounterStateKey]model.NftCounterState, len(oldStates))
	for _, old := range oldStates {
		if old.NodeID != nodeID {
			continue
		}
		oldByKey[nftCounterKey(old.ForwardID, old.Protocol, old.Direction)] = old
	}

	stateInputs := make([]repo.NftCounterStateInput, 0, len(samples))
	deltaByForward := make(map[int64]nftTrafficDelta)
	for _, sample := range samples {
		direction := strings.ToLower(strings.TrimSpace(sample.Direction))
		if direction != counterDirectionToTarget && direction != counterDirectionFromTarget {
			continue
		}

		protocol := strings.ToLower(strings.TrimSpace(sample.Protocol))
		if protocol != "tcp" && protocol != "udp" {
			continue
		}
		if sample.Bytes > uint64(math.MaxInt64) || sample.Packets > uint64(math.MaxInt64) {
			continue
		}
		ruleHash := strings.TrimSpace(hashes[sample.ForwardID])
		stateInput := repo.NftCounterStateInput{
			NodeID:        nodeID,
			ForwardID:     sample.ForwardID,
			Protocol:      protocol,
			Direction:     direction,
			RuleHash:      ruleHash,
			Bytes:         sample.Bytes,
			Packets:       sample.Packets,
			CollectedTime: nowMs,
		}

		old, exists := oldByKey[nftCounterKey(sample.ForwardID, protocol, direction)]
		// A managed nft generation is issued only after rebuilding the table,
		// including the first upgrade from legacy rules without a generation.
		knownReset := strings.HasPrefix(ruleHash, "nft:") || (strings.HasPrefix(old.RuleHash, "realm:") && strings.HasPrefix(ruleHash, "realm:"))
		if !exists || (old.RuleHash != ruleHash && !knownReset) {
			stateInputs = append(stateInputs, stateInput)
			oldByKey[nftCounterKey(sample.ForwardID, protocol, direction)] = model.NftCounterState{NodeID: nodeID, ForwardID: sample.ForwardID, Protocol: protocol, Direction: direction, RuleHash: ruleHash, Bytes: int64(sample.Bytes), Packets: int64(sample.Packets)}
			continue
		}
		if old.Bytes < 0 {
			stateInputs = append(stateInputs, stateInput)
			oldByKey[nftCounterKey(sample.ForwardID, protocol, direction)] = model.NftCounterState{NodeID: nodeID, ForwardID: sample.ForwardID, Protocol: protocol, Direction: direction, RuleHash: ruleHash, Bytes: int64(sample.Bytes), Packets: int64(sample.Packets)}
			continue
		}
		oldBytes := uint64(old.Bytes)
		if old.RuleHash != ruleHash {
			oldBytes = 0
		}
		if sample.Bytes < oldBytes {
			continue
		} // A snapshot cannot lower a generation's high-water mark.
		rawDelta := sample.Bytes - oldBytes
		if rawDelta == 0 {
			stateInputs = append(stateInputs, stateInput)
			oldByKey[nftCounterKey(sample.ForwardID, protocol, direction)] = model.NftCounterState{NodeID: nodeID, ForwardID: sample.ForwardID, Protocol: protocol, Direction: direction, RuleHash: ruleHash, Bytes: int64(sample.Bytes), Packets: int64(sample.Packets)}
			continue
		}

		delta := deltaByForward[sample.ForwardID]
		delta.ForwardID = sample.ForwardID
		rawDeltaInt := int64(rawDelta)
		if direction == counterDirectionToTarget {
			if delta.BytesIn > math.MaxInt64-rawDeltaInt {
				continue
			}
			delta.BytesIn += rawDeltaInt
		} else {
			if delta.BytesOut > math.MaxInt64-rawDeltaInt {
				continue
			}
			delta.BytesOut += rawDeltaInt
		}
		stateInputs = append(stateInputs, stateInput)
		oldByKey[nftCounterKey(sample.ForwardID, protocol, direction)] = model.NftCounterState{NodeID: nodeID, ForwardID: sample.ForwardID, Protocol: protocol, Direction: direction, RuleHash: ruleHash, Bytes: int64(sample.Bytes), Packets: int64(sample.Packets)}
		deltaByForward[sample.ForwardID] = delta
	}

	forwardIDs := make([]int64, 0, len(deltaByForward))
	for forwardID := range deltaByForward {
		forwardIDs = append(forwardIDs, forwardID)
	}
	sort.Slice(forwardIDs, func(i, j int) bool { return forwardIDs[i] < forwardIDs[j] })

	deltas := make([]nftTrafficDelta, 0, len(forwardIDs))
	for _, forwardID := range forwardIDs {
		delta := deltaByForward[forwardID]
		if delta.BytesIn == 0 && delta.BytesOut == 0 {
			continue
		}
		deltas = append(deltas, delta)
	}
	return deltas, stateInputs
}

// buildNftFlowUploadBatch applies the tunnel's billing mode and traffic ratio
// while preserving raw forwardTraffic totals for accounting integrity checks.
func buildNftFlowUploadBatch(deltas []nftTrafficDelta, metas map[int64]repo.FlowUploadForwardMeta) flowUploadBatch {
	batch := flowUploadBatch{
		forwardTraffic: make(map[int64]tunnelTrafficDelta),
		orphanServices: make(map[string]struct{}),
	}
	orderedForwardIDs := make([]int64, 0, len(deltas))
	seenForward := make(map[int64]struct{}, len(deltas))

	for _, delta := range deltas {
		if _, exists := metas[delta.ForwardID]; !exists {
			continue
		}
		raw := batch.forwardTraffic[delta.ForwardID]
		if delta.BytesIn < 0 || delta.BytesOut < 0 || raw.bytesIn > math.MaxInt64-delta.BytesIn || raw.bytesOut > math.MaxInt64-delta.BytesOut {
			continue
		}
		raw.bytesIn += delta.BytesIn
		raw.bytesOut += delta.BytesOut
		batch.forwardTraffic[delta.ForwardID] = raw
		if _, ok := seenForward[delta.ForwardID]; !ok {
			seenForward[delta.ForwardID] = struct{}{}
			orderedForwardIDs = append(orderedForwardIDs, delta.ForwardID)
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
