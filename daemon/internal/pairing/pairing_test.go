package pairing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/httpbody"
)

// A 429 from /pair/request is reported as ErrRateLimited so callers can
// tell it apart from other failures.
func TestRequest_429IsRateLimited(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(ts.Close)

	err := NewClient().Request(context.Background(), ts.URL, "WOOA-ABCD-EFGH", "test-device")
	if !errors.Is(err, ErrRateLimited) {
		t.Errorf("err=%v, want ErrRateLimited", err)
	}
}

func TestPoll_TooLarge(t *testing.T) {
	body := `{"status":"pending"}`
	body += strings.Repeat(" ", httpbody.PairingMax+1-len(body))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)

	_, err := NewClient().Poll(context.Background(), ts.URL, "WOOA-ABCD-EFGH")
	if !errors.Is(err, httpbody.ErrTooLarge) {
		t.Errorf("err=%v, want ErrTooLarge", err)
	}
}

func TestVerifyDevice_StoreErrorPageIsReadable(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("<p>This site is disabled.</p><style>.a{color:red}</style>"))
	}))
	t.Cleanup(ts.Close)

	err := NewClient().VerifyDevice(context.Background(), ts.URL, "token")

	if err == nil || !strings.HasSuffix(err.Error(), ": This site is disabled.") {
		t.Errorf("got %v", err)
	}
}

// The page's sentence comes after a stylesheet longer than 512 bytes.
func TestVerifyDevice_LargeErrorPageKeepsItsSentence(t *testing.T) {
	page := "<html><head><style>" + strings.Repeat(".a{color:red}", 100) +
		"</style></head><body><p>This site is disabled.</p></body></html>"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(ts.Close)

	err := NewClient().VerifyDevice(context.Background(), ts.URL, "token")

	if err == nil || !strings.Contains(err.Error(), "This site is disabled.") {
		t.Fatalf("want the page's sentence, got %v", err)
	}
	if strings.Contains(err.Error(), "color:red") {
		t.Errorf("error carries the stylesheet: %v", err)
	}
}

func TestRequest_RefusedByStore(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("<p>Requests to the REST API are turned off.</p>"))
			}))
			t.Cleanup(ts.Close)

			err := NewClient().Request(context.Background(), ts.URL, "WOOA-ABCD-EFGH", "test-device")

			if !errors.Is(err, ErrRequestRefused) {
				t.Fatalf("err=%v, want ErrRequestRefused", err)
			}
			want := fmt.Sprintf("pair/request: %d %s: Requests to the REST API are turned off.", status, http.StatusText(status))
			if err.Error() != want {
				t.Errorf("text = %q, want %q", err.Error(), want)
			}
		})
	}
}

func TestRequest_NetworkErrorIsNotARefusal(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	ts.Close()

	err := NewClient().Request(context.Background(), ts.URL, "WOOA-ABCD-EFGH", "test-device")

	if err == nil || errors.Is(err, ErrRequestRefused) {
		t.Errorf("err=%v, want a network error", err)
	}
}
