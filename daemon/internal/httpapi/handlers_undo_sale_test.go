package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

// seedUpdateSchema pairs a store and records the input schema of
// wooagent-products/update, so writes are validated against it.
func seedUpdateSchema(t *testing.T, st *store.Store) {
	t.Helper()
	const now = "2026-01-01T00:00:00Z"
	const schema = `{"input_schema":{"type":"object","properties":{
		"id":{"type":"integer","minimum":1},
		"regular_price":{"type":"string"},
		"sale_price":{"type":"string"}
	},"required":["id"],"additionalProperties":false}}`
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO stores (id, url, mcp_endpoint, status, paired_at, created_at, updated_at)
		  VALUES ('store_1', 'https://shop.example', 'https://shop.example/mcp', 'paired', ?, ?, ?)`,
			[]any{now, now, now}},
		{`INSERT INTO abilities (id, store_id, name, schema_json, schema_hash, trust_state, last_seen_at, created_at, updated_at)
		  VALUES ('ab_1', 'store_1', 'wooagent-products/update', ?, 'sha256:test', 'trusted', ?, ?, ?)`,
			[]any{schema, now, now, now}},
	} {
		if _, err := st.DB.ExecContext(context.Background(), q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
}

func TestUndoIssue_PriceRestoresWhatWasThere(t *testing.T) {
	cases := []struct {
		name     string
		field    string
		previous float64
		observed map[string]any
		want     string
	}{
		{"no earlier sale", "sale_price", 100, map[string]any{"regular_price_observed": "100.00"}, ""},
		{"earlier sale in effect", "sale_price", 90,
			map[string]any{"regular_price_observed": "100.00", "sale_price_observed": "90.00"}, "90.00"},
		{"earlier sale not in effect", "sale_price", 100,
			map[string]any{"regular_price_observed": "100", "sale_price_observed": "120"}, ""},
		{"no observed values", "sale_price", 90, nil, "90.00"},
		{"regular price proposal", "regular_price", 100,
			map[string]any{"regular_price_observed": "100.00"}, "100.00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts, st, mock := newUndoRig(t)
			seedUpdateSchema(t, st)
			target := map[string]any{
				"product_id":     821,
				"previous_price": tc.previous,
				"proposed_price": 95.00,
				"regular_price":  "95.00",
				"target_field":   tc.field,
			}
			for k, v := range tc.observed {
				target[k] = v
			}
			id := approveAndGetID(t, ts, map[string]any{
				"title":    "p",
				"persona":  "pricing",
				"status":   "in_review",
				"proposal": map[string]any{"type": "product_price_change", "content": "rationale", "target": target},
			})
			mock.getResponse = `{"success":true,"data":{"id":821,"` + tc.field + `":"95.00"}}`

			res := httpPostJSON(t, ts.URL+"/v1/issues/"+id+"/undo", map[string]any{})
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("undo: status=%d", res.StatusCode)
			}

			last := mock.calls[len(mock.calls)-1]
			params, _ := last.params["parameters"].(map[string]any)
			if last.params["ability_name"] != "wooagent-products/update" {
				t.Fatalf("last call = %v, want the update", last.params["ability_name"])
			}
			if got, present := params[tc.field]; !present || got != tc.want {
				t.Errorf("%s sent = %#v, want %q", tc.field, got, tc.want)
			}
		})
	}
}
