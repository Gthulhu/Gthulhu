package rest

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/Gthulhu/api/config"
	"github.com/Gthulhu/api/pkg/dmauth"
	"github.com/Gthulhu/api/pkg/logger"
)

// authMiddleware returns a middleware that lets only the given callers through.
type authMiddleware func(allowed ...dmauth.Caller) func(http.Handler) http.Handler

func newAuthMiddleware(tokenConfig config.TokenConfig) (authMiddleware, error) {
	verifier, err := dmauth.NewVerifier(os.Getenv("NODE_NAME"), tokenConfig.ManagerPublicKeyPem.Value(), tokenConfig.SchedulerPublicKeyPem.Value())
	if err != nil {
		return nil, err
	}
	return func(allowed ...dmauth.Caller) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
				if !ok {
					writeAuthError(w, r, http.StatusUnauthorized, "Authorization header must be 'Bearer <token>'")
					return
				}
				caller, claims, err := verifier.Verify(token)
				if err != nil {
					logger.Logger(r.Context()).Warn().Err(err).Msg("rejected Decision Maker token")
					writeAuthError(w, r, http.StatusUnauthorized, "Invalid or expired token")
					return
				}
				for _, c := range allowed {
					if c == caller {
						logger.Logger(r.Context()).Debug().Str("caller", string(caller)).Str("client_id", claims.ClientID).Msg("token verified")
						next.ServeHTTP(w, r)
						return
					}
				}
				writeAuthError(w, r, http.StatusForbidden, "This caller may not use this endpoint")
			})
		}
	}, nil
}

func writeAuthError(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(ErrorResponse{Success: false, Error: message}); err != nil {
		logger.Logger(r.Context()).Error().Err(err).Msg("Failed to write authentication error")
	}
}
