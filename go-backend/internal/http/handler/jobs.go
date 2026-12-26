package handler

import (
	"context"
	"log"
	"time"

	"go-backend/internal/store/repo"
)

func (h *Handler) StartBackgroundJobs() {
	if h == nil || h.repo == nil {
		return
	}

	h.jobsMu.Lock()
	if h.jobsStarted {
		h.jobsMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.jobsCancel = cancel
	h.jobsStarted = true
	h.jobsWG.Add(7)
	h.jobsMu.Unlock()

	go func() { defer h.jobsWG.Done(); h.runTelegram(ctx) }()
	go h.runTelegramAlerts(ctx)
	go h.runTelegramReports(ctx)
	go h.runDailyMaintenanceLoop(ctx)
	go h.runNodeRenewalCycleLoop(ctx)
	go h.runKernelStatusLoop(ctx)
	go h.runStatisticsFlowLoop(ctx)
}

func (h *Handler) StopBackgroundJobs() {
	if h == nil {
		return
	}

	h.jobsMu.Lock()
	if !h.jobsStarted {
		h.jobsMu.Unlock()
		return
	}
	cancel := h.jobsCancel
	h.jobsCancel = nil
	h.jobsStarted = false
	h.jobsMu.Unlock()

	if cancel != nil {
		cancel()
	}
	h.jobsWG.Wait()
}

func (h *Handler) runDailyMaintenanceLoop(ctx context.Context) {
	defer h.jobsWG.Done()

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		h.runResetAndExpiryJob(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) runResetAndExpiryJob(now time.Time) {
	if h == nil || h.repo == nil {
		return
	}

	h.challenges.prune(now)
	if err := h.repo.PruneLoginEvents(now); err != nil {
		log.Printf("login event cleanup: %v", err)
	}
	if err := h.repo.PruneBrowserSessions(now.UnixMilli()); err != nil {
		log.Printf("session cleanup: %v", err)
	}
	h.resetMonthlyFlow(now)
	h.pauseExpiredUsersForwards(now.UnixMilli())
	h.retryPendingPauseForwards()
	h.retryForwardCleanups()
}

func (h *Handler) resetMonthlyFlow(now time.Time) {
	// RollMonthlyFlows marks eligible candidates in its transaction. Process
	// the durable queue once, including unconfirmed resets from previous runs.
	if _, err := h.repo.RollMonthlyFlows(now); err != nil {
		log.Printf("monthly flow reset failed: %v", err)
	}
	h.retryPendingResumeForwards()
}

func (h *Handler) resumeMonthlyFlows(resets repo.FlowResetTargets) {
	users := make(map[int64]bool, len(resets.Users))
	for _, uid := range resets.Users {
		users[uid] = true
		h.quotaControlMu.Lock()
		h.resumeUserPausedForwards(uid)
		h.quotaControlMu.Unlock()
	}
	for _, ut := range resets.UserTunnels {
		if users[ut.UserID] {
			continue
		}
		h.quotaControlMu.Lock()
		h.resumeUserPausedForwardsOnTunnel(ut.UserID, ut.TunnelID)
		h.quotaControlMu.Unlock()
	}
}

func (h *Handler) runNodeRenewalCycleLoop(ctx context.Context) {
	defer h.jobsWG.Done()

	for {
		wait := durationUntilNextNodeRenewalCycle(time.Now())
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
			h.runNodeRenewalCycleJob(time.Now())
		}
	}
}

func durationUntilNextNodeRenewalCycle(now time.Time) time.Duration {
	next := now.Truncate(6 * time.Hour).Add(6 * time.Hour)
	return next.Sub(now)
}

func (h *Handler) runNodeRenewalCycleJob(now time.Time) {
	if h == nil || h.repo == nil {
		return
	}

	advanced, err := h.repo.AdvanceNodeRenewalCycles(now.UnixMilli())
	if err != nil {
		return
	}

	_ = advanced
}
