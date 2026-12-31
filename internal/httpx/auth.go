package httpx

import (
	"context"
	"net/http"
	"strings"
)

type TokenVerifier interface {
	VerifyToken(token string) (string, error)
}

type contextKey string

const UserIDKey contextKey = "userID"

func AuthMiddleware(verifier TokenVerifier, publicPrefixes ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, prefix := range publicPrefixes {
				if strings.HasPrefix(r.URL.Path, prefix) {
					next.ServeHTTP(w, r)
					return
				}
			}

			authToken := r.Header.Get("Authorization")
			if authToken == "" {
				http.Error(w, "No auth token provided", http.StatusUnauthorized)
				return
			}

			oid, err := verifier.VerifyToken(strings.TrimPrefix(authToken, "Bearer "))
			if err != nil {
				http.Error(w, "Error verifying token "+err.Error(), http.StatusUnauthorized)
				return
			}

			ctx := context.WithValue(r.Context(), UserIDKey, oid)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
