package uiassets

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const wantBase = "frame-ancestors 'none'; img-src 'self' data:"

// assetPath returns the path of one built asset, or "" on a placeholder build.
func assetPath(t *testing.T) string {
	t.Helper()
	assets, err := fs.Glob(embedded, "dist/assets/*")
	if err != nil {
		t.Fatalf("glob assets: %v", err)
	}
	if len(assets) == 0 {
		return ""
	}
	return strings.TrimPrefix(assets[0], "dist")
}

func noStore(context.Context) string { return "" }

func TestContentSecurityPolicy(t *testing.T) {
	// withImageHosts is the base policy plus a store origin and the image
	// hosts for its host name.
	withImageHosts := func(origin, host string) string {
		return wantBase + " " + origin +
			" https://i0.wp.com/" + host + "/" +
			" https://i1.wp.com/" + host + "/" +
			" https://i2.wp.com/" + host + "/"
	}
	for _, tc := range []struct{ name, storeURL, want string }{
		{"no store", "", wantBase},
		{"other scheme", "javascript:x", wantBase},
		{"host with a separator", "https://a;b", wantBase},
		{"host with a space", "https://a b", wantBase},
		{"IPv6 address", "http://[::1]:8881", wantBase},
		{"store", "https://shop.example",
			withImageHosts("https://shop.example", "shop.example")},
		{"store in a folder", "https://example.com/shop",
			withImageHosts("https://example.com", "example.com")},
		{"local store with a port", "http://localhost:8881",
			withImageHosts("http://localhost:8881", "localhost")},
		{"user name, path and query", "https://someone@shop.example/a;b?c=d#e",
			withImageHosts("https://shop.example", "shop.example")},
		{"upper-case host", "HTTPS://Shop.Example",
			withImageHosts("https://shop.example", "shop.example")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Handler(func(context.Context) string { return tc.storeURL })
			for _, path := range []string{"/", "/needs-review"} {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

				if got := rec.Header().Get("Content-Security-Policy"); got != tc.want {
					t.Errorf("%s: Content-Security-Policy=%q, want %q", path, got, tc.want)
				}
			}
		})
	}
}

func TestContentSecurityPolicy_AssetSkipsStoreLookup(t *testing.T) {
	asset := assetPath(t)
	if asset == "" {
		t.Skip("placeholder build has no files under /assets/")
	}
	h := Handler(func(context.Context) string {
		t.Error("asset request looked up the store")
		return "https://shop.example"
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset, nil))

	if got := rec.Header().Get("Content-Security-Policy"); got != wantBase {
		t.Errorf("Content-Security-Policy=%q, want %q", got, wantBase)
	}
}

func TestHandler_FrameHeaders(t *testing.T) {
	asset := assetPath(t)

	h := Handler(noStore)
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
