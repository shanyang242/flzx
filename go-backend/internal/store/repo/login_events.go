package repo

import (
	"errors"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	gsqlite "github.com/glebarez/sqlite"
	"go-backend/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const LoginRetention = 30 * 24 * time.Hour

type LoginQuery struct {
	From   int64  `json:"from"`
	To     int64  `json:"to"`
	IP     string `json:"ip"`
	Result string `json:"result"`
	Page   int    `json:"page"`
}
type LoginStats struct {
	IP      string `json:"ip"`
	Success int64  `json:"success"`
	Failure int64  `json:"failure"`
	Limited int64  `json:"limited"`
	Captcha int64  `json:"captcha"`
	Expired int64  `json:"expired"`
	System  int64  `json:"system"`
	LastAt  int64  `json:"lastAt"`
}
type LoginReport struct {
	Rows    []LoginStats `json:"rows"`
	HasMore bool         `json:"hasMore"`
	From    int64        `json:"from"`
	To      int64        `json:"to"`
}

var ErrLoginFilter = errors.New("请检查 IP、结果、页码或查询时间范围（最多 30 天）")

func (q *LoginQuery) normalize(now time.Time) error {
	if q.To == 0 {
		q.To = now.UnixMilli()
	}
	if q.From == 0 {
		q.From = q.To - (24 * time.Hour).Milliseconds()
	}
	if q.Page == 0 {
		q.Page = 1
	}
	if q.From < 0 || q.From >= q.To || q.To-q.From > LoginRetention.Milliseconds() || q.Page < 1 || q.Page > 100000 {
		return ErrLoginFilter
	}
	q.IP = strings.TrimSpace(q.IP)
	if q.IP != "" {
		ip, err := netip.ParseAddr(q.IP)
		if err != nil || ip.Zone() != "" {
			return ErrLoginFilter
		}
		q.IP = ip.Unmap().String()
	}
	switch q.Result {
	case "", "success", "failure", "limited", "captcha", "expired", "system":
		return nil
	}
	return ErrLoginFilter
}

func (r *Repository) RecordLogin(e model.LoginEvent) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Create(&e).Error
}
func (r *Repository) PruneLoginEvents(now time.Time) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Where("at < ?", now.Add(-LoginRetention).UnixMilli()).Delete(&model.LoginEvent{}).Error
}

func (r *Repository) LoginStats(q LoginQuery) (LoginReport, error) {
	if err := r.ensureReady(); err != nil {
		return LoginReport{}, err
	}
	if err := q.normalize(time.Now()); err != nil {
		return LoginReport{}, err
	}
	stmt := r.db.Model(&model.LoginEvent{}).Where("at >= ? AND at <= ?", q.From, q.To)
	if q.IP != "" {
		stmt = stmt.Where("ip = ?", q.IP)
	}
	if q.Result != "" {
		stmt = stmt.Where("result = ?", q.Result)
	}
	const size = 100
	out := LoginReport{Rows: []LoginStats{}, From: q.From, To: q.To}
	err := stmt.Select(`ip, sum(result='success') AS success, sum(result='failure') AS failure,
        sum(result='limited') AS limited, sum(result='captcha') AS captcha,
        sum(result='expired') AS expired, sum(result='system') AS system, max(at) AS last_at`).
		Group("ip").Order("last_at DESC, ip ASC").Offset((q.Page - 1) * size).Limit(size + 1).Scan(&out.Rows).Error
	if len(out.Rows) > size {
		out.HasMore = true
		out.Rows = out.Rows[:size]
	}
	return out, err
}

// The standalone command must never seed, migrate, or create a database.
func OpenLoginReader(path string) (*Repository, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	escaped := (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
	db, err := gorm.Open(gsqlite.Open("file:"+escaped+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}
	return &Repository{db: db, dbPath: path}, nil
}
