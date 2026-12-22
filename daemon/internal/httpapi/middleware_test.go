package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

// newAuthRig serves the full router, auth middleware included, on an
// in-memory store. The returned token is the daemon's ui-session token.
func newAuthRig(t *testing.T) (ts *httptest.Server, am *auth.Manager, token string) {
	t.Helper()
	keyring.MockInit()
	ctx := context.Background()

	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	am = auth.New(st.DB)
	token, err = am.EnsureUISession(ctx, filepath.Join(t.TempDir(), "ui-session.token"))
	if err != nil {
		t.Fatalf("ensure ui-session: %v", err)
	}

	ts = httptest.NewServer(New(st, am, nil, memSecrets{}, nil, token).Handler())
	t.Cleanup(ts.Close)
	return ts, am, token
}

func TestQueryToken_OnlyOnAskEvents(t *testing.T) {
	ts, _, token := newAuthRig(t)

	status := func(path, header string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}

	if got := status("/v1/agents?token="+token, ""); got != http.StatusUnauthorized {
		t.Errorf("query token on /v1/agents: status=%d, want 401", got)
	}
	if got := status("/v1/agents", "Bearer "+token); got != http.StatusOK {
		t.Errorf("bearer header on /v1/agents: status=%d, want 200", got)
	}
	if got := status("/v1/ask/events?token="+token, ""); got == http.StatusUnauthorized {
		t.Errorf("query token on /v1/ask/events: status=401, want it accepted")
	}
}
