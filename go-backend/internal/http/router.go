package httpserver

import (
	"net/http"

	"go-backend/internal/http/handler"
	"go-backend/internal/http/middleware"
)

func NewRouter(h *handler.Handler, jwtSecret string, origins middleware.OriginPolicy) http.Handler {
	api := http.NewServeMux()
	h.Register(api)
	auth := middleware.JWT(middleware.AuthOptions{JWTSecret: jwtSecret, GetUserAuthState: h.GetUserAuthState, BrowserClaims: h.BrowserClaims})

	mux := http.NewServeMux()
	mux.Handle("/", origins.CORS(auth(api)))
	mux.Handle("/system-info", h.WebSocketHandler(origins.Allows))
	return middleware.RequestLog(middleware.Recover(mux))
}
