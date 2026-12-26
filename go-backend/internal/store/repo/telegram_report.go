package repo

import (
	"time"

	"go-backend/internal/store/model"
	"gorm.io/gorm"
)

type TelegramRanking struct {
	Name  string
	Owner string
	Bytes int64
}

type TelegramTraffic struct {
	Yesterday, Today, Peak   int64
	PeakStart                time.Time
	HasRegularUsers          bool
	Users, Tunnels, Forwards []TelegramRanking
}

// TelegramTraffic reads one consistent snapshot. Only the hourly series records
// billed usage by date. Cumulative rankings use the forward list's raw counters.
func (r *Repository) TelegramTraffic(now time.Time, report model.TelegramDailyReport) (TelegramTraffic, error) {
	var out TelegramTraffic
	if err := r.ensureReady(); err != nil {
		return out, err
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	start, split := today.AddDate(0, 0, -1).UnixMilli(), today.UnixMilli()
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var hours []struct {
			CreatedTime int64
			Bytes       int64
		}
		if err := tx.Model(&model.StatisticsFlow{}).
			Select("created_time, SUM(flow) AS bytes").
			Where("created_time BETWEEN ? AND ? AND flow > 0", start, now.UnixMilli()).
			Group("created_time").Order("created_time").Scan(&hours).Error; err != nil {
			return err
		}
		for _, hour := range hours {
			if hour.CreatedTime >= split {
				out.Today += hour.Bytes
				continue
			}
			out.Yesterday += hour.Bytes
			if hour.Bytes > out.Peak {
				out.Peak = hour.Bytes
				out.PeakStart = time.UnixMilli(hour.CreatedTime).In(now.Location())
			}
		}

		if report.Users || report.Forwards {
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM user WHERE role_id <> 0)").Scan(&out.HasRegularUsers).Error; err != nil {
				return err
			}
		}
		rank := func(q *gorm.DB, order string, rows *[]TelegramRanking) error {
			if report.Limit > 0 {
				q = q.Limit(report.Limit)
			}
			return q.Order("bytes DESC, " + order).Scan(rows).Error
		}
		if report.Users && out.HasRegularUsers {
			q := tx.Table("statistics_flow AS s").Joins("JOIN user AS u ON u.id = s.user_id").
				Select("u.user AS name, SUM(s.flow) AS bytes").
				Where("s.created_time >= ? AND s.created_time < ? AND s.flow > 0", start, split).Group("s.user_id")
			if err := rank(q, "s.user_id", &out.Users); err != nil {
				return err
			}
		}
		if report.Tunnels {
			q := tx.Table("forward AS f").Joins("JOIN tunnel AS t ON t.id = f.tunnel_id").
				Select("t.name, SUM(f.raw_in_flow + f.raw_out_flow) AS bytes").
				Where("f.raw_in_flow + f.raw_out_flow > 0").Group("f.tunnel_id")
			if err := rank(q, "f.tunnel_id", &out.Tunnels); err != nil {
				return err
			}
		}
		if report.Forwards {
			q := tx.Table("forward AS f").Joins("LEFT JOIN user AS u ON u.id = f.user_id").
				Select("f.name, COALESCE(NULLIF(u.user, ''), f.user_name) AS owner, f.raw_in_flow + f.raw_out_flow AS bytes").
				Where("f.raw_in_flow + f.raw_out_flow > 0")
			if err := rank(q, "f.id", &out.Forwards); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
