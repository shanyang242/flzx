package handler

import (
	"context"
	"log"
	"net/http"
	"time"

	"go-backend/internal/http/response"
	"go-backend/internal/store/model"
)

const statisticsFlowRetention = 48 * time.Hour

type statisticsFlowPoint struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"userId"`
	Flow      int64  `json:"flow"`
	TotalFlow int64  `json:"totalFlow"`
	Time      string `json:"time"`
	Timestamp int64  `json:"timestamp"`
}

func statisticsFlowWindow24h(now time.Time) (time.Time, time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	currentHour := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, loc)
	windowStart := currentHour.Add(-23 * time.Hour)
	windowEnd := currentHour.Add(time.Hour)
	return windowStart, windowEnd
}

// buildHourlyStatisticsFlowSeries returns 24 chronological hourly buckets ending
// at the current hour. When userID is 0, rows from all users are aggregated per hour.
func buildHourlyStatisticsFlowSeries(rows []model.StatisticsFlow, userID int64, now time.Time) []statisticsFlowPoint {
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	windowStart, windowEnd := statisticsFlowWindow24h(now)
	windowStartMs := windowStart.UnixMilli()
	windowEndMs := windowEnd.UnixMilli()
	const hourMs = int64(time.Hour / time.Millisecond)

	points := make([]statisticsFlowPoint, 24)
	for i := 0; i < 24; i++ {
		slot := windowStart.Add(time.Duration(i) * time.Hour)
		points[i] = statisticsFlowPoint{
			UserID:    userID,
			Time:      slot.In(loc).Format("15:00"),
			Timestamp: slot.UnixMilli(),
		}
	}

	for _, row := range rows {
		if row.CreatedTime < windowStartMs || row.CreatedTime >= windowEndMs {
			continue
		}
		idx := int((row.CreatedTime - windowStartMs) / hourMs)
		if idx < 0 || idx >= len(points) {
			continue
		}
		if row.Flow > 0 {
			points[idx].Flow += row.Flow
		}
		if userID > 0 {
			points[idx].ID = row.ID
			points[idx].TotalFlow = row.TotalFlow
		} else {
			points[idx].TotalFlow += row.TotalFlow
		}
	}

	return points
}

func (h *Handler) flowStatistics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		response.WriteJSON(w, response.ErrDefault("请求失败"))
		return
	}
	now := time.Now()
	windowStart, _ := statisticsFlowWindow24h(now)
	rows, err := h.repo.ListStatisticsFlowsSince(windowStart.UnixMilli())
	if err != nil {
		response.WriteJSON(w, response.Err(-2, err.Error()))
		return
	}
	response.WriteJSON(w, response.OK(buildHourlyStatisticsFlowSeries(rows, 0, now)))
}

func (h *Handler) runStatisticsFlowLoop(ctx context.Context) {
	defer h.jobsWG.Done()

	h.pruneOldStatisticsFlow(time.Now())
	for {
		wait := durationUntilNextHour(time.Now())
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-timer.C:
			h.pruneOldStatisticsFlow(time.Now())
		}
	}
}

func durationUntilNextHour(now time.Time) time.Duration {
	if now.IsZero() {
		now = time.Now()
	}
	next := now.Truncate(time.Hour).Add(time.Hour)
	return next.Sub(now)
}

func (h *Handler) pruneOldStatisticsFlow(now time.Time) {
	if h == nil || h.repo == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	cutoffMs := now.Add(-statisticsFlowRetention).UnixMilli()
	// With a fall-back clock change, yesterday's first hour can be more
	// than 48 hours old by the time a late report runs.
	if cfg := h.telegram.active.Load(); cfg != nil && cfg.Enabled && cfg.DailyReport.Enabled {
		if loc, err := reportLocation(cfg.DailyReport.TimeZone); err == nil {
			local := now.In(loc)
			start := time.Date(local.Year(), local.Month(), local.Day()-1, 0, 0, 0, 0, loc)
			cutoffMs = min(cutoffMs, start.UnixMilli())
		}
	}
	if err := h.repo.DeleteStatisticsFlowsBefore(cutoffMs); err != nil {
		log.Printf("prune statistics_flow failed: %v", err)
	}
}
