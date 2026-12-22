package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
)

// handleCreateSession exchanges a one-time sign-in code for the embedded UI's
// session token. The route takes no bearer token: the code is the credential.
func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSONBody(w, r, &req, "bad_json") {
		return
	}
	// Checked before redeeming so that a code isn't used up for nothing.
	if s.uiSessionToken == "" {
		writeError(w, http.StatusServiceUnavailable, "signin_unavailable",
			"Sign-in is not available on this daemon.")
		return
	}
	if err := s.auth.RedeemSigninCode(r.Context(), req.Code); err != nil {
		if errors.Is(err, auth.ErrInvalidSigninCode) {
			writeError(w, http.StatusUnauthorized, "signin_invalid",
				"That sign-in link has expired or was already used.")
			return
		}
		slog.Error("sign-in: redeem code", "err", err)
		writeError(w, http.StatusInternalServerError, "signin_error", "sign-in failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"token": s.uiSessionToken})
}
