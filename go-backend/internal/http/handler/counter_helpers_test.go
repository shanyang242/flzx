package handler

import (
	"log"
	"time"

	"go-backend/internal/store/repo"
)

// Test adapters drive the transactional accounting path without a live agent.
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

// accountRealmCounters commits counter deltas to the database without running
// quota enforcement (safe when called under quotaControlMu or kernel apply locks).
func (h *Handler) accountRealmCounters(nodeID int64, epoch string, counters []agentKernelCounter, now time.Time) (flowUploadBatch, bool) {
	sequence, err := h.repo.NextCounterSnapshot(nodeID, "kernel")
	if err != nil {
		return flowUploadBatch{}, false
	}
	var batch flowUploadBatch
	applied, err := h.repo.ApplyCounterSnapshot(nodeID, "kernel", sequence, epoch, func(tx *repo.Repository) error {
		var err error
		batch, err = (&Handler{repo: tx}).applyRealmCountersTx(nodeID, epoch, counters, now)
		return err
	})
	if err != nil {
		log.Printf("realm accounting failed: %v", err)
		return flowUploadBatch{}, false
	}
	return batch, applied
}

// applyRealmCounters credits realm forwards with the traffic the agent
// counted on their ports, the same way nftables forwards are accounted.
func (h *Handler) applyRealmCounters(nodeID int64, epoch string, counters []agentKernelCounter, now time.Time) {
	if batch, applied := h.accountRealmCounters(nodeID, epoch, counters, now); applied {
		h.enforceFlowUploadBatch(nodeID, batch)
	}
}

func (h *Handler) syncForwardServices(forward *forwardRecord) error {
	_, err := h.syncForwardServicesWithWarnings(forward)
	return err
}
