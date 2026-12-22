package uiassets

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler_FrameHeaders(t *testing.T) {
	assets, err := fs.Glob(embedded, "dist/assets/*")
	if err != nil {
		t.Fatalf("glob assets: %v", err)
	}
	asset := ""
	if len(assets) > 0 {
		asset = strings.TrimPrefix(assets[0], "dist")
	}

	h := Handler("test-token")
	for _, tc := range []struct{ name, path string }{
		{"root", "/"},
		{"deep link", "/onboard/store"},
		{"asset", asset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.path == "" {
				t.Skip("placeholder build has no files under /assets/")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))

			if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
				t.Errorf("X-Frame-Options=%q, want DENY", got)
			}
			if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
				t.Errorf("Content-Security-Policy=%q, want frame-ancestors 'none'", got)
			}
		})
	}
}
