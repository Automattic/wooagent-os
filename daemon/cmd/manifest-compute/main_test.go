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

func TestFetchAbilities_ErrorsAreShort(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"error status", http.StatusInternalServerError},
		{"undecodable body", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write(bytes.Repeat([]byte("x"), 32<<10))
			}))
			defer ts.Close()

			_, err := fetchAbilities(ts.Client(), ts.URL, "user", "pass", 100)
			if err == nil || len(err.Error()) >= 1000 {
				t.Errorf("want an error under 1000 characters, got %v", err != nil)
			}
		})
	}
}
