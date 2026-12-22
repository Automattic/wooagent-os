package mcp

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wooagent-os/wooagent-os/daemon/internal/httpbody"
)

// fakeAdapter is a minimal stand-in for the WP MCP Adapter's JSON-RPC
// endpoint. It records the last Authorization header and dispatches
// tools/call to per-name handlers so tests assert both the wire format
// and the auth scheme.
type fakeAdapter struct {
	lastAuth string
	handlers map[string]func(args map[string]any) (string, error)
}

func newFakeAdapter() *fakeAdapter {
	return &fakeAdapter{handlers: map[string]func(map[string]any) (string, error){}}
}

func (f *fakeAdapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.lastAuth = r.Header.Get("Authorization")
	body, _ := io.ReadAll(r.Body)
	var rpc struct {
		ID     int64           `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(body, &rpc)

	switch rpc.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "test-session")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpc.ID,
			"result": map[string]any{
				"protocolVersion": protocolVersion,
				"serverInfo":      map[string]any{"name": "fake", "version": "0"},
			},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusOK)
	case "tools/call":
		var p struct {
			Name      string                 `json:"name"`
			Arguments map[string]any         `json:"arguments"`
		}
		_ = json.Unmarshal(rpc.Params, &p)
		h, ok := f.handlers[p.Name]
		if !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": rpc.ID,
				"error": map[string]any{"code": -32601, "message": "no handler for " + p.Name},
			})
			return
		}
		text, err := h(p.Arguments)
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": rpc.ID,
				"result": map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": rpc.ID,
			"result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
			},
		})
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// DiscoverAbilities accepts both shapes the adapter might return: a
// {"success", "data"} envelope wrapping an {"abilities": [...]} object,
// or a bare array.
func TestDiscoverAbilities_AcceptsBothShapes(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{
			name: "envelope_with_object",
			payload: `{"success":true,"data":{"abilities":[
				{"name":"a","description":"A"},
				{"name":"b","description":"B"}
			]}}`,
		},
		{
			name:    "bare_array",
			payload: `[{"name":"a","description":"A"},{"name":"b","description":"B"}]`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fa := newFakeAdapter()
			fa.handlers[ToolDiscoverAbilities] = func(_ map[string]any) (string, error) {
				return c.payload, nil
			}
			ts := httptest.NewServer(fa)
			defer ts.Close()

			c := NewClient(Config{Endpoint: ts.URL, BearerToken: "tok"})
			if _, err := c.Initialize(context.Background()); err != nil {
				t.Fatalf("init: %v", err)
			}
			abs, err := c.DiscoverAbilities(context.Background())
			if err != nil {
				t.Fatalf("discover: %v", err)
			}
			if len(abs) != 2 || abs[0].Name != "a" || abs[1].Name != "b" {
				t.Errorf("got %+v", abs)
			}
		})
	}
}

// GetAbilityInfo unwraps the envelope and falls back to the requested
// name when the server omits it from the payload.
func TestGetAbilityInfo_UnwrapsEnvelope(t *testing.T) {
	fa := newFakeAdapter()
	fa.handlers[ToolGetAbilityInfo] = func(args map[string]any) (string, error) {
		// Echo the requested name back. Permissions left in two orders to
		// confirm we don't sort here — that's the runner's responsibility.
		return `{"success":true,"data":{
			"description":"a description",
			"input_schema":{"type":"object"},
			"permissions":["x","y"]
		}}`, nil
	}
	ts := httptest.NewServer(fa)
	defer ts.Close()

	c := NewClient(Config{Endpoint: ts.URL, BearerToken: "tok"})
	if _, err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}
	info, err := c.GetAbilityInfo(context.Background(), "wooagent-products/list")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if info.Name != "wooagent-products/list" {
		t.Errorf("name fallback failed: %q", info.Name)
	}
	if info.Description != "a description" {
		t.Errorf("description=%q", info.Description)
	}
	if len(info.InputSchema) == 0 {
		t.Errorf("input_schema missing")
	}
}

// BearerToken takes precedence over Username/Password — the device-pair
// path must use Authorization: Bearer, not Basic. (Basic only reappears
// when BearerToken is empty.)
func TestAuthScheme_BearerWinsOverBasic(t *testing.T) {
	fa := newFakeAdapter()
	fa.handlers[ToolDiscoverAbilities] = func(_ map[string]any) (string, error) {
		return `[]`, nil
	}
	ts := httptest.NewServer(fa)
	defer ts.Close()

	c := NewClient(Config{
		Endpoint:    ts.URL,
		Username:    "user", Password: "pw",
		BearerToken: "device-token",
	})
	if _, err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := c.DiscoverAbilities(context.Background()); err != nil {
		t.Fatalf("discover: %v", err)
	}
	if !strings.HasPrefix(fa.lastAuth, "Bearer ") {
		t.Errorf("auth=%q, want Bearer-prefixed", fa.lastAuth)
	}
	if !strings.Contains(fa.lastAuth, "device-token") {
		t.Errorf("token not on the wire: %q", fa.lastAuth)
	}
}

// Basic auth is still used when only Username/Password are set — the
// pre-pair fallback path the original mcp-probe relied on.
func TestAuthScheme_BasicWhenNoBearer(t *testing.T) {
	fa := newFakeAdapter()
	fa.handlers[ToolDiscoverAbilities] = func(_ map[string]any) (string, error) {
		return `[]`, nil
	}
	ts := httptest.NewServer(fa)
	defer ts.Close()

	c := NewClient(Config{Endpoint: ts.URL, Username: "user", Password: "pw"})
	if _, err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := c.DiscoverAbilities(context.Background()); err != nil {
		t.Fatalf("discover: %v", err)
	}
	if !strings.HasPrefix(fa.lastAuth, "Basic ") {
		t.Errorf("auth=%q, want Basic-prefixed", fa.lastAuth)
	}
}

// A failed envelope (success=false) surfaces as a Go error so callers
// don't accidentally cache a malformed schema.
func TestDiscoverAbilities_FailedEnvelope_ReturnsError(t *testing.T) {
	fa := newFakeAdapter()
	fa.handlers[ToolDiscoverAbilities] = func(_ map[string]any) (string, error) {
		return `{"success":false,"data":{},"error":"plugin disabled"}`, nil
	}
	ts := httptest.NewServer(fa)
	defer ts.Close()

	c := NewClient(Config{Endpoint: ts.URL, BearerToken: "tok"})
	if _, err := c.Initialize(context.Background()); err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := c.DiscoverAbilities(context.Background()); err == nil {
		t.Errorf("expected error on success=false")
	}
}

func TestCallTool_SessionLost_ReturnsSentinel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Mimic the server's "invalid session" response shape.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32000,"message":"invalid or expired session"}}`))
	}))
	defer srv.Close()

	c := NewClient(Config{Endpoint: srv.URL})
	// Bypass Initialize: set a stale session id directly so the next CallTool
	// hits the "session invalid" server response.
	c.setSessionID("stale-session")
	_, err := c.CallTool(context.Background(), "any", nil)
	if !errors.Is(err, ErrSessionLost) {
		t.Fatalf("want ErrSessionLost, got %v", err)
	}
	// The client must auto-invalidate the stale session id so the next
	// Initialize call triggers a fresh handshake.
	if got := c.SessionID(); got != "" {
		t.Errorf("session id not cleared after ErrSessionLost: %q", got)
	}
}

func TestCallTool_ConnectionRefused_ReturnsTransportSentinel(t *testing.T) {
	// Closed listener — Dial will fail.
	c := NewClient(Config{Endpoint: "http://127.0.0.1:1"})
	_, err := c.Initialize(context.Background())
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("want ErrTransport, got %v", err)
	}
}

// Concurrent Initialize callers must serialize: only the first does the
// handshake, the rest see the cached session. Verifies the fix for the race
// surfaced in the DSGWOO-1361 codex review (pep.go calls Initialize on every
// dispatch, so without serialization the WP MCP Adapter would see N
// concurrent handshakes and the shared sessionID could be torn between
// writers).
func TestInitialize_ConcurrentCallersSerialize(t *testing.T) {
	var initCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var rpc struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &rpc)
		if rpc.Method == "initialize" {
			initCalls.Add(1)
			w.Header().Set("Mcp-Session-Id", "the-one-session")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": rpc.ID,
				"result": map[string]any{
					"protocolVersion": protocolVersion,
					"serverInfo":      map[string]any{"name": "fake", "version": "0"},
				},
			})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := NewClient(Config{Endpoint: srv.URL, BearerToken: "tok"})

	const N = 20
	var wg sync.WaitGroup
	wg.Add(N)
	errs := make([]error, N)
	for i := 0; i < N; i++ {
		i := i
		go func() {
			defer wg.Done()
			_, err := c.Initialize(context.Background())
			errs[i] = err
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("Initialize[%d] err: %v", i, err)
		}
	}
	if got := initCalls.Load(); got != 1 {
		t.Errorf("server saw %d initialize calls, want exactly 1", got)
	}
	if got := c.SessionID(); got != "the-one-session" {
		t.Errorf("session id = %q, want the-one-session", got)
	}
}

func TestCallTool_DecodeErrorOmitsBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "Warning: Undefined variable in plugin.php on line 3\n"+
			`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"canary@example.test"}]}}`)
	}))
	defer ts.Close()

	_, err := NewClient(Config{Endpoint: ts.URL}).CallTool(context.Background(), ToolExecuteAbility, map[string]any{})
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("want ErrTransport, got %v", err)
	}
	if strings.Contains(err.Error(), "canary@example.test") {
		t.Errorf("error carries the response body: %v", err)
	}
}

func TestCallTool_GzipResponseOverLimit(t *testing.T) {
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	chunk := bytes.Repeat([]byte(" "), 1<<20)
	for i := 0; i < 200; i++ {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatalf("gzip: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(packed.Bytes())
	}))
	defer ts.Close()

	c := NewClient(Config{Endpoint: ts.URL, BearerToken: "tok"})
	start := time.Now()
	_, err := c.CallTool(context.Background(), "any-tool", map[string]any{})
	elapsed := time.Since(start)

	if !errors.Is(err, httpbody.ErrTooLarge) {
		t.Fatalf("err=%v, want ErrTooLarge", err)
	}
	if errors.Is(err, ErrTransport) {
		t.Errorf("err=%v, must not be ErrTransport", err)
	}
	if elapsed >= time.Second {
		t.Errorf("call took %s, want under 1s", elapsed)
	}
}

func TestCallTool_LargeErrorStatusStillClassifies(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
	}))
	defer ts.Close()

	c := NewClient(Config{Endpoint: ts.URL, BearerToken: "tok"})
	_, err := c.CallTool(context.Background(), "any-tool", map[string]any{})

	if !errors.Is(err, ErrStoreGone) {
		t.Fatalf("err=%v, want ErrStoreGone", err)
	}
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("err=%v, want a StatusError", err)
	}
	if len(se.Body) != httpbody.ErrorMax {
		t.Errorf("len(Body)=%d, want %d", len(se.Body), httpbody.ErrorMax)
	}
}

func TestCallTool_LongErrorsAreShortened(t *testing.T) {
	long := strings.Repeat("x", 1<<20)
	reply := func(key string, value any) string {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, key: value})
		return string(b)
	}
	textResult := func(text string, isError bool) string {
		return reply("result", map[string]any{
			"isError": isError,
			"content": []map[string]any{{"type": "text", "text": text}},
		})
	}
	failed, _ := json.Marshal(map[string]any{"success": false, "data": map[string]any{}, "error": long})

	callTool := func(c *Client) error {
		_, err := c.CallTool(context.Background(), "any-tool", map[string]any{})
		return err
	}
	discover := func(c *Client) error {
		_, err := c.DiscoverAbilities(context.Background())
		return err
	}
	info := func(c *Client) error {
		_, err := c.GetAbilityInfo(context.Background(), "wooagent-products/get")
		return err
	}

	for _, tc := range []struct {
		name     string
		status   int
		response string
		call     func(*Client) error
	}{
		{"json-rpc error", 200, reply("error", map[string]any{"code": -1, "message": long}), callTool},
		{"json-rpc error on http 400", 400, reply("error", map[string]any{"code": -1, "message": long[:32<<10]}), callTool},
		{"tool error", 200, textResult(long, true), callTool},
		{"undecodable body", 200, long, callTool},
		{"discover error", 200, textResult(string(failed), false), discover},
		{"ability info error", 200, textResult(string(failed), false), info},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.response)
			}))
			defer ts.Close()

			err := tc.call(NewClient(Config{Endpoint: ts.URL}))
			if err == nil {
				t.Fatal("want an error")
			}
			if n := len(err.Error()); n >= 1000 {
				t.Errorf("error is %d characters, want under 1000", n)
			}
		})
	}
}

func TestCallTool_SessionLostAfterLongText(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": 1,
			"error": map[string]any{"code": -32000, "message": strings.Repeat("filler ", 300) + "session expired"},
		})
	}))
	defer ts.Close()

	c := NewClient(Config{Endpoint: ts.URL})
	c.setSessionID("stale-session")
	_, err := c.callToolOnce(context.Background(), "any-tool", nil)
	if !errors.Is(err, ErrSessionLost) {
		t.Fatalf("want ErrSessionLost, got %v", err)
	}
}
