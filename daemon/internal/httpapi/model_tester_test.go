package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/httpbody"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestModelTester_TooLarge(t *testing.T) {
	body := `{"data":[],"models":[]}`
	body += strings.Repeat(" ", httpbody.ModelListMax+1-len(body))
	tester := &realModelTester{client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}}

	for _, args := range []ModelTestArgs{
		{Kind: "openai", APIKey: "key"},
		{Kind: "ollama", Endpoint: "http://ollama.example.test"},
	} {
		t.Run(args.Kind, func(t *testing.T) {
			out := tester.Test(context.Background(), args)
			if out.OK {
				t.Errorf("OK=true, want false")
			}
			if !strings.Contains(out.Message, httpbody.ErrTooLarge.Error()) {
				t.Errorf("Message=%q, want it to name the size limit", out.Message)
			}
		})
	}
}
