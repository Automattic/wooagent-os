package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/httpbody"
)

func TestFetchAbilities_TooLarge(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
		_, _ = w.Write(bytes.Repeat([]byte(" "), httpbody.StoreMax))
	}))
	defer ts.Close()

	_, err := fetchAbilities(ts.Client(), ts.URL, "user", "pass", 100)
	if !errors.Is(err, httpbody.ErrTooLarge) {
		t.Errorf("err=%v, want ErrTooLarge", err)
	}
}
