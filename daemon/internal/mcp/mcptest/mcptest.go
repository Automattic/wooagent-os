// Package mcptest provides a fake store for tests: a real *mcp.Client
// talking to an in-process server that stands in for the WordPress MCP
// Adapter.
package mcptest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
)

// Ability answers one call to a store ability. params arrive as decoded
// JSON, so numbers are float64. The returned value becomes the response's
// data; a returned error becomes an unsuccessful response carrying its
// message.
type Ability = func(params map[string]any) (any, error)

// New returns a client whose server answers initialize and
// mcp-adapter-execute-ability, dispatching by ability name. Calling an
// ability that is not in the map fails with an error naming it. The server
// closes when the test ends.
func New(t testing.TB, abilities map[string]Ability) *mcp.Client {
	t.Helper()
	srv := httptest.NewServer(handler(abilities))
	t.Cleanup(srv.Close)
	return mcp.NewClient(mcp.Config{Endpoint: srv.URL})
}

func handler(abilities map[string]Ability) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var rpc struct {
			ID     int64  `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string `json:"name"`
				Arguments struct {
					AbilityName string         `json:"ability_name"`
					Parameters  map[string]any `json:"parameters"`
				} `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reply := func(key string, value any) {
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc.ID, key: value})
		}
		fail := func(message string) {
			reply("error", map[string]any{"code": -32601, "message": message})
		}

		switch rpc.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "test-session")
			reply("result", map[string]any{
				"serverInfo": map[string]any{"name": "mcptest", "version": "0"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusOK)
		case "tools/call":
			if rpc.Params.Name != mcp.ToolExecuteAbility {
				fail("mcptest: unsupported tool " + rpc.Params.Name)
				return
			}
			name := rpc.Params.Arguments.AbilityName
			ability, ok := abilities[name]
			if !ok {
				fail(fmt.Sprintf("mcptest: no fake for ability %q", name))
				return
			}
			envelope := map[string]any{"success": true}
			if data, err := ability(rpc.Params.Arguments.Parameters); err != nil {
				envelope = map[string]any{"success": false, "error": err.Error()}
			} else {
				envelope["data"] = data
			}
			text, err := json.Marshal(envelope)
			if err != nil {
				fail("mcptest: encode " + name + ": " + err.Error())
				return
			}
			reply("result", map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(text)}},
			})
		default:
			fail("mcptest: unsupported method " + rpc.Method)
		}
	}
}
