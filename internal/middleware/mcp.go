package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/co-wallet/backend/internal/apperr"
	"github.com/co-wallet/backend/internal/httputil"
)

type mcpReadAuthenticator interface {
	AuthenticateRead(ctx context.Context, token string) (string, error)
}

// MCPAuth authorizes each HTTP request independently of any MCP session ID.
func MCPAuth(auth mcpReadAuthenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
			if !strings.EqualFold(scheme, "Bearer") || token == "" {
				w.Header().Set("WWW-Authenticate", "Bearer")
				httputil.JSONError(w, "unauthorized", http.StatusUnauthorized)
				return
			}

			userID, err := auth.AuthenticateRead(r.Context(), token)
			if err != nil {
				if errors.Is(err, apperr.ErrUnauthorized) {
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					httputil.JSONError(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				httputil.HandleServiceError(w, err)
				return
			}
			ctx := context.WithValue(r.Context(), ContextUserID, userID)
			ctx = context.WithValue(ctx, ContextIsAdmin, false)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
