package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/wooagent-os/wooagent-os/daemon/internal/auth"
	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

type sessionReply struct {
	Token string `json:"token"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func postSession(t *testing.T, ts *httptest.Server, body string) (*http.Response, sessionReply) {
	t.Helper()
	res, err := http.Post(ts.URL+"/v1/session", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("post /v1/session: %v", err)
	}
	defer res.Body.Close()
	var reply sessionReply
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
		t.Fatalf("decode reply (status %d): %v", res.StatusCode, err)
	}
	return res, reply
}

func TestSession_ExchangesCodeForWorkingToken(t *testing.T) {
	ts, am, token := newAuthRig(t)

	code, err := am.CreateSigninCode(context.Background())
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	body := `{"code":"` + code + `"}`

	res, reply := postSession(t, ts, body)
	if res.StatusCode != http.StatusOK || reply.Token != token {
		t.Fatalf("exchange: status=%d, token matches=%t", res.StatusCode, reply.Token == token)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control=%q, want no-store", got)
	}

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/v1/agents", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+reply.Token)
	agents, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get /v1/agents: %v", err)
	}
	agents.Body.Close()
	if agents.StatusCode != http.StatusOK {
		t.Errorf("/v1/agents with returned token: status=%d, want 200", agents.StatusCode)
	}

	res, reply = postSession(t, ts, body)
	if res.StatusCode != http.StatusUnauthorized || reply.Error.Code != "signin_invalid" {
		t.Errorf("second exchange: status=%d code=%q, want 401 signin_invalid", res.StatusCode, reply.Error.Code)
	}
	if want := "That sign-in link has expired or was already used."; reply.Error.Message != want {
		t.Errorf("message=%q, want %q", reply.Error.Message, want)
	}
}

func TestSession_EmptyCodeIsInvalid(t *testing.T) {
	ts, _, _ := newAuthRig(t)

	res, reply := postSession(t, ts, `{"code":""}`)
	if res.StatusCode != http.StatusUnauthorized || reply.Error.Code != "signin_invalid" {
		t.Errorf("status=%d code=%q, want 401 signin_invalid", res.StatusCode, reply.Error.Code)
	}
}

func TestSession_NoUITokenKeepsCode(t *testing.T) {
	keyring.MockInit()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	am := auth.New(st.DB)
	ts := httptest.NewServer(New(st, am, nil, memSecrets{}, nil, "").Handler())
	t.Cleanup(ts.Close)

	code, err := am.CreateSigninCode(ctx)
	if err != nil {
		t.Fatalf("create code: %v", err)
	}
	res, reply := postSession(t, ts, `{"code":"`+code+`"}`)
	if res.StatusCode != http.StatusServiceUnavailable || reply.Error.Code != "signin_unavailable" {
		t.Errorf("status=%d code=%q, want 503 signin_unavailable", res.StatusCode, reply.Error.Code)
	}
	if err := am.RedeemSigninCode(ctx, code); err != nil {
		t.Errorf("code after a 503: %v, want it still redeemable", err)
	}
}

func TestSession_DatabaseErrorIsNotAnExpiredLink(t *testing.T) {
	ts, am, _ := newAuthRig(t)
	if _, err := am.DB.Exec(`DROP TABLE ui_signin_codes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}

	res, reply := postSession(t, ts, `{"code":"abc"}`)
	if res.StatusCode != http.StatusInternalServerError || reply.Error.Code != "signin_error" {
		t.Errorf("status=%d code=%q, want 500 signin_error", res.StatusCode, reply.Error.Code)
	}
}

func TestPagePolicy_FollowsPairedStore(t *testing.T) {
	ts, am, _ := newAuthRig(t)
	policy := func() string {
		t.Helper()
		res, err := http.Get(ts.URL + "/")
		if err != nil {
			t.Fatalf("get /: %v", err)
		}
		res.Body.Close()
		return res.Header.Get("Content-Security-Policy")
	}

	const base = "frame-ancestors 'none'; img-src 'self' data:"
	if got := policy(); got != base {
		t.Errorf("before pairing: %q, want %q", got, base)
	}

	if _, err := am.DB.Exec(
		`INSERT INTO stores (id, url, mcp_endpoint, status, paired_at, created_at, updated_at)
		 VALUES ('store_1', 'https://shop.example', 'https://shop.example/mcp', 'paired',
		         '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatalf("pair store: %v", err)
	}

	want := base + " https://shop.example https://i0.wp.com/shop.example/" +
		" https://i1.wp.com/shop.example/ https://i2.wp.com/shop.example/"
	if got := policy(); got != want {
		t.Errorf("after pairing: %q, want %q", got, want)
	}
}

func TestPage_NeverContainsToken(t *testing.T) {
	ts, _, token := newAuthRig(t)

	for _, host := range []string{"localhost:7777", "127.0.0.1:7777", "[::1]:7777", "other.example"} {
		t.Run(host, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Host = host
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("get /: %v", err)
			}
			defer res.Body.Close()
			body, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			page := string(body)
			if strings.Contains(page, token) || strings.Contains(page, "__WOOAGENT_TOKEN__") {
				t.Error("page carries the session token")
			}
			if !strings.Contains(page, "window.__WOOAGENT_EMBEDDED__=true") {
				t.Error("page is missing the embedded marker")
			}
		})
	}
}
