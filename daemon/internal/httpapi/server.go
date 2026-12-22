package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"github.com/wooagent-os/wooagent-os/daemon/internal/abilities"
	"github.com/wooagent-os/wooagent-os/daemon/internal/activation"
	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
	"github.com/wooagent-os/wooagent-os/daemon/internal/manifest"
	"github.com/wooagent-os/wooagent-os/daemon/internal/pairing"
	"github.com/wooagent-os/wooagent-os/daemon/internal/pep"
	"github.com/wooagent-os/wooagent-os/daemon/internal/scheduler"
	"github.com/wooagent-os/wooagent-os/daemon/internal/secrets"
	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
	"github.com/wooagent-os/wooagent-os/daemon/internal/uiassets"
	"github.com/wooagent-os/wooagent-os/daemon/internal/version"
)

// PairingClient is the daemon-facing interface to the Companion Plugin's
// /pair/* REST endpoints. Defined here as an interface so handler tests
// can inject a fake without spinning up a real plugin install.
type PairingClient interface {
	Request(ctx context.Context, storeURL, code, deviceName string) error
	Poll(ctx context.Context, storeURL, code string) (pairing.PollResult, error)
	Revoke(ctx context.Context, storeURL, deviceToken string) error
	VerifyDevice(ctx context.Context, storeURL, deviceToken string) error
}

// Server wraps a chi router configured with the v1 API, CORS, and bearer-token
// auth. Callers pass it to http.Server.
//
// `pep` is the gate every store-mutating call routes through (PRD §8.4.2).
// It carries the MCP client internally; the Server does not hold one
// directly because the rule "no orchestrator → MCP shortcut" is enforced by
// having pep.Invoke be the only path. pep may be nil for UI-only daemon
// runs; approve returns 503 in that case.
//
// `secrets` is the OS-keychain wrapper used by /v1/stores and
// /v1/model-providers to store device tokens and API keys without
// persisting plaintext to disk. Required: New panics if nil. Tests pass an
// in-memory backend installed via keyring.MockInit().
type Server struct {
	router         chi.Router
	store          *store.Store
	auth           *auth.Manager
	pep            *pep.PEP
	secrets        secrets.Store
	modelTester    ModelTester
	pairing        PairingClient
	abilities      *abilities.Runner
	scheduler      *scheduler.Scheduler
	askCfg         *AskConfig
	uiSessionToken string
	activation     activation.Config
}

// New wires a Server with all required collaborators.
//
// `uiSessionToken` is the bearer token the daemon resolves at startup
// (via auth.Manager.EnsureUISession) for the embedded UI. Persists across
// restarts via paths.UISessionFile. The UI receives it from POST
// /v1/session in exchange for a one-time sign-in code. Pass "" to disable
// that exchange.
//
// `m` is the pre-signed ability manifest. Threaded through to the
// abilities Runner so SeedAll / SeedManifest can pre-populate the
// abilities table at startup (DSGWOO-1361 cold-start UX fix).
func New(st *store.Store, am *auth.Manager, p *pep.PEP, sec secrets.Store, m *manifest.Manifest, uiSessionToken string) *Server {
	if sec == nil {
		panic("httpapi.New: secrets.Store is required")
	}
	s := &Server{
		store:          st,
		auth:           am,
		pep:            p,
		secrets:        sec,
		modelTester:    newRealModelTester(),
		pairing:        pairing.NewClient(),
		abilities:      abilities.New(st.DB, sec, m),
		uiSessionToken: uiSessionToken,
		activation:     activation.ConfigFromEnv(),
	}
	s.router = s.buildRouter()
	return s
}

// SetAbilitiesRunner overrides the auto-wired ability discovery runner.
// Tests inject a runner with a fake MCPClientFactory; the daemon main
// uses this to override PollInterval / Logger before serving traffic.
func (s *Server) SetAbilitiesRunner(r *abilities.Runner) { s.abilities = r }

// Abilities returns the runner so the daemon main can drive the startup
// sweep + periodic ticker without re-creating it.
func (s *Server) Abilities() *abilities.Runner { return s.abilities }

// SetScheduler is called by the daemon main after the scheduler is started
// so the manual-trigger handler can enqueue runs. Optional; nil scheduler
// means /v1/runs POST returns 503.
func (s *Server) SetScheduler(sch *scheduler.Scheduler) { s.scheduler = sch }

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()

	r.Use(chimw.RequestID)
	r.Use(chimw.RealIP)
	r.Use(chimw.Recoverer)
	r.Use(chimw.Timeout(30 * time.Second))
	r.Use(requestLogger)

	// The UI is served from a different origin (Vite dev server at 5173;
	// static hosts later). Permit any origin reflected back; bearer-token
	// auth is the real security boundary.
	r.Use(cors.Handler(cors.Options{
		AllowOriginFunc:  func(r *http.Request, origin string) bool { return true },
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Authorization", "Content-Type", "Accept"},
		AllowCredentials: false,
		MaxAge:           300,
	}))

	// Two routes need no bearer token: /v1/health, so the UI can probe
	// connectivity before it has a token to offer, and /v1/session, where a
	// one-time sign-in code is the credential. Everything else requires
	// bearer auth.
	r.Get("/v1/health", s.handleHealth)
	r.Post("/v1/session", s.handleCreateSession)

	r.Group(func(r chi.Router) {
		r.Use(s.bearerAuth)
		r.Get("/v1/agents", s.handleListAgents)
		r.Patch("/v1/agents/{slug}", s.handlePatchAgent)
		r.Get("/v1/agents/{slug}/lessons", s.handleGetLessons)
		r.Get("/v1/issues", s.handleListIssues)
		r.Post("/v1/issues", s.handleCreateIssue)
		r.Get("/v1/issues/{id}", s.handleGetIssue)
		r.Post("/v1/issues/{id}/approve", s.handleApproveIssue)
		r.Post("/v1/issues/{id}/reject", s.handleRejectIssue)
		r.Post("/v1/issues/{id}/dismiss", s.handleDismissIssue)
		r.Post("/v1/issues/{id}/undo", s.handleUndoIssue)
		r.Get("/v1/batches", s.handleListBatches)
		r.Post("/v1/batches", s.handleCreateBatch)
		r.Get("/v1/batches/{id}", s.handleGetBatch)
		r.Post("/v1/batches/{id}/approve-all", s.handleApproveBatch)
		r.Post("/v1/batches/{id}/reject-all", s.handleRejectBatch)
		r.Get("/v1/abilities", s.handleListAbilities)
		r.Post("/v1/abilities/{id}/trust", s.handleTrustAbility)
		r.Post("/v1/abilities/{id}/revoke", s.handleRevokeAbility)
		r.Post("/v1/abilities/{id}/restore", s.handleRestoreAbility)
		r.Get("/v1/stores", s.handleListStores)
		r.Post("/v1/stores", s.handleCreateStore)
		r.Get("/v1/stores/{id}", s.handleGetStore)
		r.Delete("/v1/stores/{id}", s.handleDeleteStore)
		r.Post("/v1/stores/{id}/refresh-abilities", s.handleRefreshStoreAbilities)
		r.Get("/v1/model-providers", s.handleListModelProviders)
		r.Post("/v1/model-providers", s.handleCreateModelProvider)
		r.Post("/v1/model-providers/test", s.handleTestModelProvider)
		r.Delete("/v1/model-providers/{id}", s.handleDeleteModelProvider)
		r.Get("/v1/runs", s.handleListRuns)
		r.Get("/v1/runs/{id}", s.handleGetRun)
		r.Post("/v1/runs", s.handleCreateRun)
		r.Post("/v1/runs/{id}/cancel", s.handleCancelRun)
		r.Post("/v1/ask", s.handleAsk)
		r.Get("/v1/ask/events", s.handleAskEvents)
		r.Get("/v1/ask/suggestions", s.handleAskSuggestions)
	})

	// Catch-all handler: API paths get the JSON 404 envelope (existing
	// behavior); everything else falls through to the embedded UI so
	// `wooagent run` serves a working app at `/` without a separate UI
	// process. The Vite dev server on :5173 still works in parallel —
	// CORS above permits any origin.
	uiHandler := uiassets.Handler(func(ctx context.Context) string {
		return store.CurrentStoreURL(ctx, s.store.DB)
	})
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			writeError(w, http.StatusNotFound, "not_found", "no route matches")
			return
		}
		uiHandler.ServeHTTP(w, r)
	})

	return r
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"version":        version.Version,
		"schema_version": version.SchemaVersion,
	})
}

// Serve serves on ln until ctx is cancelled, and closes ln. It returns the first
// error from http.Server.Serve (other than http.ErrServerClosed, which is folded
// into nil) or the context error if shutdown times out.
//
// Timeouts: ReadHeaderTimeout caps the slow-loris read budget; ReadTimeout
// caps the whole request including body (large enough to accommodate Ask
// payloads with embedded conversation history); WriteTimeout caps response
// emission (Ask is a streaming SSE endpoint, so this is generous);
// IdleTimeout closes keep-alive connections that are otherwise free for
// attackers to hold open.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	errs := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if err != nil && err != http.ErrServerClosed {
			errs <- err
			return
		}
		errs <- nil
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		return nil
	case err := <-errs:
		return err
	}
}

// ---------- shared helpers ----------

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError emits the canonical {"error":{"code","message"}} envelope.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	})
}

// maxRequestBodyBytes caps daemon-side JSON bodies. 2 MiB sits above the
// realistic ceiling for the Ask endpoint (which embeds conversation history
// — the largest body shape the daemon accepts) and well above every other
// handler. Set well below Anthropic's request ceiling so a body large enough
// to break the limit could only come from a misbehaving or hostile client.
const maxRequestBodyBytes = 2 << 20 // 2 MiB

// decodeJSONBody is the canonical request-body decoder. It caps the body at
// maxRequestBodyBytes via http.MaxBytesReader and rejects unknown JSON fields
// so typo'd keys surface as 400s instead of silently no-op'ing. On error it
// writes the canonical {"error":{"code","message"}} envelope and returns
// false — the caller's responsibility is just `if !decodeJSONBody(...) { return }`.
//
// Over-limit bodies map to 413 with code "request_too_large"; malformed JSON
// (including unknown-field rejections) maps to 400 with the supplied bad-body
// code so callers can preserve their existing error code strings.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, badBodyCode string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large",
				fmt.Sprintf("request body exceeds %d bytes", maxErr.Limit))
			return false
		}
		writeError(w, http.StatusBadRequest, badBodyCode, err.Error())
		return false
	}
	return true
}
