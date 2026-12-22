package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

// newSigninManager returns a Manager on a fully migrated, file-backed
// database, so every pooled connection sees the same data.
func newSigninManager(t *testing.T) *Manager {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "wooagent.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return New(s.DB)
}

func mustCreateSigninCode(t *testing.T, m *Manager) string {
	t.Helper()
	code, err := m.CreateSigninCode(context.Background())
	if err != nil {
		t.Fatalf("CreateSigninCode: %v", err)
	}
	return code
}

func expireSigninCodes(t *testing.T, m *Manager) {
	t.Helper()
	if _, err := m.DB.Exec(`UPDATE ui_signin_codes SET expires_at = ?`, time.Now().Unix()-1); err != nil {
		t.Fatalf("expire codes: %v", err)
	}
}

func TestSigninCode_IsRandomURLSafeAndShortLived(t *testing.T) {
	m := newSigninManager(t)
	before := time.Now()
	code := mustCreateSigninCode(t, m)

	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil {
		t.Fatalf("code is not unpadded base64url: %v", err)
	}
	if len(raw) != 32 {
		t.Errorf("code carries %d bytes, want 32", len(raw))
	}
	var expiresAt int64
	if err := m.DB.QueryRow(`SELECT expires_at FROM ui_signin_codes`).Scan(&expiresAt); err != nil {
		t.Fatalf("read expires_at: %v", err)
	}
	if lo, hi := before.Add(SigninCodeTTL).Unix(), time.Now().Add(SigninCodeTTL).Unix(); expiresAt < lo || expiresAt > hi {
		t.Errorf("expires_at = %d, want between %d and %d", expiresAt, lo, hi)
	}
	if other := mustCreateSigninCode(t, m); other == code {
		t.Error("two calls returned the same code")
	}
}

func TestSigninCode_WorksOnce(t *testing.T) {
	m := newSigninManager(t)
	ctx := context.Background()
	code := mustCreateSigninCode(t, m)

	if err := m.RedeemSigninCode(ctx, code); err != nil {
		t.Fatalf("first redeem: %v", err)
	}
	if err := m.RedeemSigninCode(ctx, code); !errors.Is(err, ErrInvalidSigninCode) {
		t.Errorf("second redeem: got %v, want ErrInvalidSigninCode", err)
	}
}

func TestSigninCode_Expires(t *testing.T) {
	m := newSigninManager(t)
	code := mustCreateSigninCode(t, m)
	expireSigninCodes(t, m)

	if err := m.RedeemSigninCode(context.Background(), code); !errors.Is(err, ErrInvalidSigninCode) {
		t.Errorf("redeem expired code: got %v, want ErrInvalidSigninCode", err)
	}
}

func TestSigninCode_CreateRemovesExpired(t *testing.T) {
	m := newSigninManager(t)
	mustCreateSigninCode(t, m)
	expireSigninCodes(t, m)
	mustCreateSigninCode(t, m)

	var n int
	if err := m.DB.QueryRow(`SELECT COUNT(*) FROM ui_signin_codes`).Scan(&n); err != nil {
		t.Fatalf("count codes: %v", err)
	}
	if n != 1 {
		t.Errorf("table holds %d codes, want only the new one", n)
	}
}

func TestSigninCode_SurvivesWrongGuess(t *testing.T) {
	m := newSigninManager(t)
	ctx := context.Background()
	code := mustCreateSigninCode(t, m)

	for _, guess := range []string{"wrong", ""} {
		if err := m.RedeemSigninCode(ctx, guess); !errors.Is(err, ErrInvalidSigninCode) {
			t.Errorf("redeem %q: got %v, want ErrInvalidSigninCode", guess, err)
		}
	}
	if err := m.RedeemSigninCode(ctx, code); err != nil {
		t.Errorf("redeem real code: %v", err)
	}
}

func TestSigninCode_ConcurrentRedeem(t *testing.T) {
	m := newSigninManager(t)
	code := mustCreateSigninCode(t, m)

	const n = 20
	start := make(chan struct{})
	results := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- m.RedeemSigninCode(context.Background(), code)
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	succeeded := 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case !errors.Is(err, ErrInvalidSigninCode):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 {
		t.Errorf("%d redeems succeeded, want exactly 1", succeeded)
	}
}

func TestSigninCode_StoresHashOnly(t *testing.T) {
	m := newSigninManager(t)
	code := mustCreateSigninCode(t, m)

	rows, err := m.DB.Query(`SELECT * FROM ui_signin_codes`)
	if err != nil {
		t.Fatalf("query codes: %v", err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	seen := 0
	for rows.Next() {
		seen++
		values := make([]string, len(cols))
		dest := make([]any, len(cols))
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		for i, v := range values {
			if strings.Contains(v, code) {
				t.Errorf("column %s contains the code", cols[i])
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if seen != 1 {
		t.Errorf("table holds %d rows, want 1", seen)
	}
}

func TestMigration024_RotatesUISession(t *testing.T) {
	m := newSigninManager(t)
	ctx := context.Background()
	tokenFile := filepath.Join(t.TempDir(), "ui-session.token")

	old, err := m.EnsureUISession(ctx, tokenFile)
	if err != nil {
		t.Fatalf("EnsureUISession: %v", err)
	}
	if _, err := m.Mint(ctx, "manual"); err != nil {
		t.Fatalf("Mint: %v", err)
	}

	// Run the migration again over the rows above.
	body, err := os.ReadFile("../store/migrations/024_ui_signin_codes.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if _, err := m.DB.Exec(`DROP TABLE ui_signin_codes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if _, err := m.DB.Exec(string(body)); err != nil {
		t.Fatalf("run migration: %v", err)
	}

	var names string
	if err := m.DB.QueryRow(`SELECT group_concat(name) FROM auth_tokens`).Scan(&names); err != nil {
		t.Fatalf("list tokens: %v", err)
	}
	if names != "manual" {
		t.Errorf("remaining tokens = %q, want %q", names, "manual")
	}

	fresh, err := m.EnsureUISession(ctx, tokenFile)
	if err != nil {
		t.Fatalf("EnsureUISession after migration: %v", err)
	}
	if fresh == old {
		t.Error("EnsureUISession returned the previous token, want a new one")
	}
}
