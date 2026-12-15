package contract_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go-backend/internal/http/handler"
)

func TestFlowEndpointsContract(t *testing.T) {
	h := handler.New(nil, "secret")
	mux := http.NewServeMux()
	h.Register(mux)

	t.Run("flow test healthcheck returns test", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/flow/test", nil)
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("status=%d want=200", res.Code)
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(body) != "test" {
			t.Fatalf("expected %q, got %q", "test", string(body))
		}
	})

	for _, path := range []string{"/flow/config?secret=abc", "/flow/upload?secret=abc", "/flow/upload/v2?secret=abc"} {
		t.Run("legacy endpoint removed "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, req)
			if res.Code != http.StatusNotFound {
				t.Fatalf("status=%d want=404 for %s", res.Code, path)
			}
		})
	}
}
