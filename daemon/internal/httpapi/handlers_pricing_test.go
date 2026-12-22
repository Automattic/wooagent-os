package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"

	asktools "github.com/wooagent-os/wooagent-os/daemon/internal/ask/tools"

	"github.com/wooagent-os/wooagent-os/daemon/internal/manifest"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp/mcptest"
	"github.com/wooagent-os/wooagent-os/daemon/internal/pep"
	"github.com/wooagent-os/wooagent-os/daemon/internal/store"
)

// Tests for the pricing-persona side of the approve dispatch table. The
// marketing path is exercised in handlers_batches_test.go; here we lock in
// (1) buildParams shape for product_price_change, (2) the helper that
// canonicalises decimal prices, and (3) that an end-to-end approve actually
// invokes the MCP `wooagent-products/update` ability with the right
// regular_price string.

// recordingMCP captures the params passed to CallTool so we can assert the
// dispatch built the right payload. The fakeMCP in handlers_batches_test.go
// only counts calls; this records the wire-level args.
type recordingMCP struct {
	tool   string
	params any
	calls  int
}

func (r *recordingMCP) Initialize(_ context.Context) (mcp.ServerInfo, error) {
	return mcp.ServerInfo{}, nil
}

func (r *recordingMCP) CallTool(_ context.Context, tool string, params any) (mcp.ToolCallResult, error) {
	r.calls++
	r.tool = tool
	r.params = params
	return mcp.ToolCallResult{Content: []mcp.ContentPart{{Type: "text", Text: `{"success":true}`}}}, nil
}

func TestApproveDispatch_ProductPriceChange_BuildParamsShape(t *testing.T) {
	d, ok := approveDispatchByType["product_price_change"]
	if !ok {
		t.Fatalf("product_price_change dispatch not registered")
	}
	if d.ability != "wooagent-products/update" {
		t.Errorf("ability = %q, want wooagent-products/update", d.ability)
	}

	cases := []struct {
		name      string
		target    map[string]any
		wantField string // which key the dispatch writes into; default regular_price
		wantPrice string
		wantErr   bool
	}{
		{
			name:      "string price preserved (default target_field)",
			target:    map[string]any{"product_id": 821, "regular_price": "29.99"},
			wantField: "regular_price",
			wantPrice: "29.99",
		},
		{
			name:      "float price canonicalised to 2dp",
			target:    map[string]any{"product_id": 821, "regular_price": 29.9},
			wantField: "regular_price",
			wantPrice: "29.90",
		},
		{
			name:      "int price canonicalised",
			target:    map[string]any{"product_id": 821, "regular_price": 30},
			wantField: "regular_price",
			wantPrice: "30.00",
		},
		{
			name:      "explicit target_field=regular_price",
			target:    map[string]any{"product_id": 821, "regular_price": "29.99", "target_field": "regular_price"},
			wantField: "regular_price",
			wantPrice: "29.99",
		},
		{
			name:      "target_field=sale_price writes sale_price",
			target:    map[string]any{"product_id": 821, "regular_price": "40.00", "target_field": "sale_price"},
			wantField: "sale_price",
			wantPrice: "40.00",
		},
		{
			name:    "invalid target_field rejected",
			target:  map[string]any{"product_id": 821, "regular_price": "29.99", "target_field": "msrp"},
			wantErr: true,
		},
		{
			name:    "zero price rejected",
			target:  map[string]any{"product_id": 821, "regular_price": 0},
			wantErr: true,
		},
		{
			name:    "negative price rejected",
			target:  map[string]any{"product_id": 821, "regular_price": -5.0},
			wantErr: true,
		},
		{
			name:    "missing regular_price",
			target:  map[string]any{"product_id": 821},
			wantErr: true,
		},
		{
			name:    "missing product_id",
			target:  map[string]any{"regular_price": "29.99"},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params, _, err := d.buildParams("rationale ignored for price changes", nil, tc.target)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got params=%v", params)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if params["id"] != 821 {
				t.Errorf("id = %v, want 821", params["id"])
			}
			if got := params[tc.wantField]; got != tc.wantPrice {
				t.Errorf("params[%q] = %q, want %q", tc.wantField, got, tc.wantPrice)
			}
			// Only the chosen field should be present, not both.
			other := "regular_price"
			if tc.wantField == "regular_price" {
				other = "sale_price"
			}
			if _, present := params[other]; present {
				t.Errorf("params should not carry %q when target_field=%q; got %v", other, tc.wantField, params)
			}
			if _, hasDesc := params["description"]; hasDesc {
				t.Errorf("price-change params should NOT carry description; got %v", params)
			}
		})
	}
}

// End-to-end: create a price-change issue, approve it, assert MCP got
// invoked with the right payload and the issue moved to status=done.
func TestApproveIssue_ProductPriceChange_EndToEnd(t *testing.T) {
	rig := newPricingTestRig(t)

	// Seed pricing agent (issues.persona FK).
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := rig.store.DB.ExecContext(context.Background(),
		`INSERT INTO agents(persona, name, enabled, created_at, updated_at) VALUES('pricing', 'Pricing Agent', 1, ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	createBody := map[string]any{
		"title":    "Price change · Cashmere Scarf · $39.00 → $44.99 (+15.4%)",
		"persona":  "pricing",
		"status":   "in_review",
		"priority": "medium",
		"proposal": map[string]any{
			"type":    "product_price_change",
			"content": "Median of 4 cashmere scarves at independent retailers is $46.50; current $39 trails the band.",
			"target": map[string]any{
				"product_id":     821,
				"product_name":   "Cashmere Scarf",
				"product_sku":    "SCARF-001",
				"currency":       "USD",
				"previous_price": 39.00,
				"proposed_price": 44.99,
				"regular_price":  "44.99",
				"percent_change": 15.4,
				"direction":      "increase",
				"sources": []map[string]any{
					{"url": "https://example.com/a", "comparable_product": "Brand X cashmere scarf", "observed_price": 49.0},
					{"url": "https://example.com/b", "comparable_product": "Brand Y cashmere scarf", "observed_price": 45.0},
					{"url": "https://example.com/c", "comparable_product": "Brand Z cashmere scarf", "observed_price": 46.0},
				},
			},
		},
	}
	res := httpPostJSON(t, rig.ts.URL+"/v1/issues", createBody)
	if res.StatusCode != http.StatusCreated {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(res.Body)
		res.Body.Close()
		t.Fatalf("create issue: status=%d body=%s", res.StatusCode, body.String())
	}
	var created struct {
		Issue struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	res.Body.Close()
	if created.Issue.ID == "" {
		t.Fatalf("created issue has no id")
	}

	approveRes := httpPostJSON(t, rig.ts.URL+"/v1/issues/"+created.Issue.ID+"/approve", map[string]any{})
	if approveRes.StatusCode != http.StatusOK {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(approveRes.Body)
		approveRes.Body.Close()
		t.Fatalf("approve: status=%d body=%s", approveRes.StatusCode, body.String())
	}
	approveRes.Body.Close()

	if rig.rec.tool != "mcp-adapter-execute-ability" {
		t.Errorf("MCP tool = %q, want mcp-adapter-execute-ability", rig.rec.tool)
	}
	pmap, ok := rig.rec.params.(map[string]any)
	if !ok {
		t.Fatalf("MCP params not a map: %T", rig.rec.params)
	}
	if pmap["ability_name"] != "wooagent-products/update" {
		t.Errorf("MCP ability_name = %q, want wooagent-products/update", pmap["ability_name"])
	}
	inner, _ := pmap["parameters"].(map[string]any)
	if inner == nil {
		t.Fatalf("MCP parameters missing or wrong type: %#v", pmap)
	}
	if inner["id"] != 821 {
		t.Errorf("MCP parameters.id = %v, want 821", inner["id"])
	}
	if inner["regular_price"] != "44.99" {
		t.Errorf("MCP parameters.regular_price = %v, want %q", inner["regular_price"], "44.99")
	}
	if _, hasDesc := inner["description"]; hasDesc {
		t.Errorf("MCP parameters should not carry description for a price change")
	}

	var status string
	if err := rig.store.DB.QueryRowContext(context.Background(),
		`SELECT status FROM issues WHERE id = ?`, created.Issue.ID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "done" {
		t.Errorf("issue status = %q, want done", status)
	}
}

type pricingRig struct {
	ts    *httptest.Server
	store *store.Store
	rec   *recordingMCP
}

func newPricingTestRig(t *testing.T) *pricingRig {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	m := &manifest.Manifest{
		Version: 1,
		Entries: []manifest.Entry{{
			Ability:        "wooagent-products/update",
			NamespaceOwner: "test",
			// Placeholder hash bypasses the PEP hash gate (DSGWOO-1361);
			// this fixture tests pricing handlers, not drift.
			SchemaHash:    manifest.PlaceholderSchemaHash,
			Scope:         manifest.ScopePropose,
			Reversibility: 0.6,
			Personas:      []manifest.Persona{manifest.PersonaPricing},
		}},
	}
	lookup, err := manifest.NewLookup(m)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	rec := &recordingMCP{}
	p := pep.New(lookup, rec, st.DB, nil)
	s := &Server{store: st, pep: p}

	r := chi.NewRouter()
	r.Post("/v1/issues", s.handleCreateIssue)
	r.Post("/v1/issues/{id}/approve", s.handleApproveIssue)

	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return &pricingRig{ts: ts, store: st, rec: rec}
}

func TestApproveIssue_PersistsAppliedValue(t *testing.T) {
	rig := newPricingTestRig(t)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := rig.store.DB.ExecContext(context.Background(),
		`INSERT INTO agents(persona, name, enabled, created_at, updated_at) VALUES('pricing', 'Pricing', 1, ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	createBody := map[string]any{
		"title":    "Regular price change",
		"persona":  "pricing",
		"status":   "in_review",
		"priority": "medium",
		"proposal": map[string]any{
			"type":    "product_price_change",
			"content": "rationale",
			"target": map[string]any{
				"product_id":     821,
				"product_name":   "Wool Throw",
				"product_sku":    "WT-1",
				"currency":       "USD",
				"previous_price": 35.00,
				"proposed_price": 40.00,
				"regular_price":  "40.00",
				"percent_change": 14.3,
				"direction":      "increase",
				"sources": []map[string]any{
					{"url": "https://a/", "comparable_product": "X", "observed_price": 42.0},
					{"url": "https://b/", "comparable_product": "Y", "observed_price": 39.0},
					{"url": "https://c/", "comparable_product": "Z", "observed_price": 41.0},
				},
			},
		},
	}
	res := httpPostJSON(t, rig.ts.URL+"/v1/issues", createBody)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create: status=%d", res.StatusCode)
	}
	var created struct {
		Issue struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	res.Body.Close()

	approveRes := httpPostJSON(t, rig.ts.URL+"/v1/issues/"+created.Issue.ID+"/approve", map[string]any{})
	if approveRes.StatusCode != http.StatusOK {
		t.Fatalf("approve: status=%d", approveRes.StatusCode)
	}
	approveRes.Body.Close()

	// MCP got the regular_price write (this branch ships without
	// target_field awareness; sale-price-aware writes land in the
	// dsgwoo-sale-price-aware branch).
	pmap, _ := rig.rec.params.(map[string]any)
	inner, _ := pmap["parameters"].(map[string]any)
	if inner["regular_price"] != "40.00" {
		t.Errorf("MCP regular_price = %v, want \"40.00\"", inner["regular_price"])
	}

	// applied_value must be persisted as the value we wrote — that is
	// the comparable the undo handler's staleness check will use.
	var applied sql.NullString
	if err := rig.store.DB.QueryRow(
		`SELECT applied_value FROM issues WHERE id = ?`, created.Issue.ID,
	).Scan(&applied); err != nil {
		t.Fatalf("read applied_value: %v", err)
	}
	if !applied.Valid || applied.String != "40.00" {
		t.Errorf("applied_value = %v (valid=%v), want \"40.00\"", applied.String, applied.Valid)
	}
}

// A price proposal made in chat carries what approve and undo read.
func TestChatPriceProposal_IsApprovable(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.DB.Close() })
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := st.DB.Exec(
		`INSERT OR IGNORE INTO agents (persona, name, enabled, created_at, updated_at, cadence_seconds, max_attempts)
		 VALUES ('pricing', 'Pricing', 1, ?, ?, 21600, 3)`, now, now,
	); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	client := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return map[string]any{"id": 7, "name": "Wool Throw", "type": "simple", "regular_price": "100.00"}, nil
		},
	})
	tool := &asktools.ProduceRecommendationTool{DB: st.DB, MCP: client, Currency: "USD"}
	if _, err := tool.Execute(ctx, json.RawMessage(`{"product_id":7,"proposed_price":90,"rationale":"Comparable listings.",
		"sources":[{"retailer":"Brooklinen","price":88},{"retailer":"Parachute","price":92},{"retailer":"Boll & Branch","price":95}]}`,
	)); err != nil {
		t.Fatalf("execute: %v", err)
	}

	var raw string
	if err := st.DB.QueryRow(`SELECT proposal_target FROM issues`).Scan(&raw); err != nil {
		t.Fatalf("read target: %v", err)
	}
	var target map[string]any
	if err := json.Unmarshal([]byte(raw), &target); err != nil {
		t.Fatalf("decode target: %v", err)
	}
	params, _, err := approveDispatchByType["product_price_change"].buildParams("", nil, target)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if want := map[string]any{"id": 7, "regular_price": "90.00"}; !reflect.DeepEqual(params, want) {
		t.Errorf("params = %#v, want %#v", params, want)
	}
	field, value, uerr := buildUndoParams("product_price_change", target)
	if uerr != nil {
		t.Fatalf("buildUndoParams: %+v", uerr)
	}
	if field != "regular_price" || value != "100.00" {
		t.Errorf("undo writes %s=%q, want regular_price=%q", field, value, "100.00")
	}
}

// failingAbilityMCP answers every call with an unsuccessful ability envelope.
type failingAbilityMCP struct{ recordingMCP }

func (*failingAbilityMCP) CallTool(context.Context, string, any) (mcp.ToolCallResult, error) {
	text := `{"success":false,"error":"` + strings.Repeat("x", 1<<20) + `"}`
	return mcp.ToolCallResult{Content: []mcp.ContentPart{{Type: "text", Text: text}}}, nil
}

func TestApproveIssue_LongAbilityErrorIsShortened(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := st.DB.ExecContext(ctx,
		`INSERT INTO agents(persona, name, enabled, created_at, updated_at) VALUES('pricing', 'Pricing Agent', 1, ?, ?)`,
		now, now,
	); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	lookup, err := manifest.NewLookup(&manifest.Manifest{
		Version: 1,
		Entries: []manifest.Entry{{
			Ability:        "wooagent-products/update",
			NamespaceOwner: "test",
			SchemaHash:     manifest.PlaceholderSchemaHash,
			Scope:          manifest.ScopePropose,
			Reversibility:  0.6,
			Personas:       []manifest.Persona{manifest.PersonaPricing},
		}},
	})
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	s := &Server{store: st, pep: pep.New(lookup, &failingAbilityMCP{}, st.DB, nil)}
	r := chi.NewRouter()
	r.Post("/v1/issues", s.handleCreateIssue)
	r.Post("/v1/issues/{id}/approve", s.handleApproveIssue)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	res := httpPostJSON(t, ts.URL+"/v1/issues", map[string]any{
		"title":    "Price change",
		"persona":  "pricing",
		"status":   "in_review",
		"priority": "medium",
		"proposal": map[string]any{
			"type":    "product_price_change",
			"content": "Price change.",
			"target":  map[string]any{"product_id": 821, "regular_price": "44.99", "proposed_price": 44.99},
		},
	})
	var created struct {
		Issue struct {
			ID string `json:"id"`
		} `json:"issue"`
	}
	err = json.NewDecoder(res.Body).Decode(&created)
	res.Body.Close()
	if err != nil || created.Issue.ID == "" {
		t.Fatalf("create issue: status=%d err=%v", res.StatusCode, err)
	}

	approveRes := httpPostJSON(t, ts.URL+"/v1/issues/"+created.Issue.ID+"/approve", map[string]any{})
	body, _ := io.ReadAll(approveRes.Body)
	approveRes.Body.Close()

	if !strings.Contains(string(body), "ability_failed") {
		t.Fatalf("want ability_failed, got status=%d body of %d bytes", approveRes.StatusCode, len(body))
	}
	if len(body) >= 1000 {
		t.Errorf("response is %d bytes, want under 1000", len(body))
	}
}
