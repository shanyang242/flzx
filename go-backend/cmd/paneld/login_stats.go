package main

import (
	"flag"
	"fmt"
	"io"
	"time"

	"go-backend/internal/store/repo"
)

func loginStats(path string, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("login-stats", flag.ContinueOnError)
	var q repo.LoginQuery
	since := fs.Duration("since", 24*time.Hour, "查询时长，例如 24h、168h，最长 720h")
	fs.StringVar(&q.IP, "ip", "", "精确筛选 IPv4 或 IPv6")
	fs.StringVar(&q.Result, "result", "", "success, failure, limited, captcha, expired, system")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if *since <= 0 || *since > repo.LoginRetention || fs.NArg() != 0 {
		return repo.ErrLoginFilter
	}
	now := time.Now()
	q.From, q.To = now.Add(-*since).UnixMilli(), now.UnixMilli()
	r, err := repo.OpenLoginReader(path)
	if err != nil {
		return err
	}
	defer r.Close()
	for q.Page = 1; ; q.Page++ {
		report, err := r.LoginStats(q)
		if err != nil {
			return err
		}
		if q.Page == 1 && len(report.Rows) == 0 {
			fmt.Fprintln(w, "所选时间内没有登录记录")
		}
		for _, row := range report.Rows {
			fmt.Fprintf(w, "%s  成功 %d  失败 %d  限流 %d  人机验证 %d  挑战失效 %d  系统异常 %d  最近 %s\n", row.IP, row.Success, row.Failure, row.Limited, row.Captcha, row.Expired, row.System, time.UnixMilli(row.LastAt).Format(time.RFC3339))
		}
		if !report.HasMore {
			return nil
		}
	}
}
