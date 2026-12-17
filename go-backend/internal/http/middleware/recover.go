package middleware

import (
	"log"
	"net/http"

	"go-backend/internal/http/response"
)

func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("http panic recovered (%s %s): %v", r.Method, r.URL.Path, rec)
				response.WriteJSON(w, response.ErrInternal())
			}
		}()
		next.ServeHTTP(w, r)
	})
}
