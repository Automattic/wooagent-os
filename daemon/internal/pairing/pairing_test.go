package pairing

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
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
