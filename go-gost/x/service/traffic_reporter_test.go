package service

import (
	"bytes"
	"context"
	"errors"
	"github.com/go-gost/x/config"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildReportURLCandidatesNeverDowngrades(t *testing.T) {
	for _, tc := range []struct{ addr, scheme string }{
		{"panel.example.com:443", "https"},
		{"https://panel.example.com:443/path", "https"},
		{"wss://panel.example.com:443", "https"},
		{"http://panel.example.com:6365", "http"},
		{"ws://panel.example.com:6365", "http"},
	} {
		upload, config := buildReportURLCandidates(tc.addr, "a&b")
		for _, candidates := range [][]string{upload, config} {
			if len(candidates) != 1 || !strings.HasPrefix(candidates[0], tc.scheme+"://panel.example.com:") || !strings.Contains(candidates[0], "secret=a%26b") {
				t.Fatalf("%s: unexpected candidates %v", tc.addr, candidates)
			}
		}
	}
}

func TestReportDoesNotDowngradeAfterTLSFailure(t *testing.T) {
	orig := reportDo
	defer func() { reportDo = orig }()
	for _, addr := range []string{"https://panel.example.com:443", "panel.example.com:443"} {
		var calls []string
		reportDo = func(_ context.Context, req *http.Request, _ time.Duration) (*http.Response, error) {
			calls = append(calls, req.URL.String())
			return nil, errors.New("TLS verification failed")
		}
		upload, config := buildReportURLCandidates(addr, "test-secret")
		for _, targets := range [][]string{upload, config} {
			calls = nil
			preferred := "http://panel.example.com:443/flow/upload?secret=test-secret"
			ok, err := postJSONWithFallback(context.Background(), targets, []byte("[]"), "test", time.Second, &preferred)
			if ok || err == nil || len(calls) != 1 || !strings.HasPrefix(calls[0], "https://") {
				t.Fatalf("TLS failure caused downgrade: %v, %v", calls, err)
			}
		}
	}
}

func TestReportAllowsExplicitHTTP(t *testing.T) {
	orig := reportDo
	defer func() { reportDo = orig }()
	calls := 0
	reportDo = func(_ context.Context, req *http.Request, _ time.Duration) (*http.Response, error) {
		calls++
		if req.URL.Scheme != "http" {
			t.Fatal("explicit HTTP not honored")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}
	targets, _ := buildReportURLCandidates("http://panel.example.com:6365", "test-secret")
	var preferred string
	ok, err := postJSONWithFallback(context.Background(), targets, []byte("[]"), "test", time.Second, &preferred)
	if !ok || err != nil || calls != 1 || preferred != targets[0] {
		t.Fatalf("explicit HTTP: %v %v %d", ok, err, calls)
	}
}

func TestReportDoesNotFollowRedirects(t *testing.T) {
	hits := 0
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+"/?secret=test", http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	req, err := http.NewRequest(http.MethodPost, source.URL+"/?secret=test", strings.NewReader("encrypted report"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := reportDo(context.Background(), req, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect || hits != 0 {
		t.Fatalf("report followed redirect: status=%d hits=%d", resp.StatusCode, hits)
	}
}

func TestConfigReportDoesNotPersistStaleRuntime(t *testing.T) {
	previous, path := config.Global(), config.PersistPath()
	defer config.Set(previous)
	defer config.SetPersistPath(path)
	config.Set(&config.Config{Services: []*config.ServiceConfig{{Name: "old-runtime"}}})
	filename := filepath.Join(t.TempDir(), "gost.json")
	candidate := []byte(`{"services":[{"name":"new-on-disk"}]}`)
	if err := os.WriteFile(filename, candidate, 0600); err != nil {
		t.Fatal(err)
	}
	config.SetPersistPath(filename)
	config.EnablePersist()
	report, err := getConfigData()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(report, []byte("old-runtime")) {
		t.Fatalf("unexpected report: %s", report)
	}
	saved, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, candidate) {
		t.Fatalf("report overwrote candidate config: %s", saved)
	}
}
