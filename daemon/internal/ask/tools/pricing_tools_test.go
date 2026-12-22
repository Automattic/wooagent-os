package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp/mcptest"
)

// TestProduceRecommendation_HappyPath asserts the tool writes an Issue
// + Run pair with the cadence-mode pricing proposal shape — title with
// before→after, proposal_type=product_price_change, sources array
// preserved in proposal_target.
func TestProduceRecommendation_HappyPath(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	store, _ := productStore(t, map[string]any{
		"id": 7, "name": "Wool Throw", "sku": "WT-001", "type": "simple",
		"regular_price": "28.00",
	})
	tool := &ProduceRecommendationTool{DB: db, MCP: store, Currency: "USD"}

	input, _ := json.Marshal(produceRecommendationInput{
		ProductID:     7,
		ProposedPrice: 24.00,
		Rationale:     "Mid-tier retailers are pricing comparable throws in the $22-$26 range.",
		Sources: []pricingSource{
			{Retailer: "Brooklinen", Price: 22.00},
			{Retailer: "Parachute", Price: 25.00},
			{Retailer: "Boll & Branch", Price: 26.00},
		},
	})
	out, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var resp produceOutput
	json.Unmarshal([]byte(out), &resp)
	if !resp.OK || resp.ProposalID == "" {
		t.Fatalf("expected ok+id, got %+v", resp)
	}

	var title, ptype, pcontent, ptargetJSON, dedup string
	db.QueryRow(
		`SELECT title, proposal_type, proposal_content, proposal_target, dedup_key
		   FROM issues WHERE id = ?`, resp.ProposalID,
	).Scan(&title, &ptype, &pcontent, &ptargetJSON, &dedup)

	if !strings.Contains(title, "$28.00") || !strings.Contains(title, "$24.00") {
		t.Errorf("title %q missing before/after prices", title)
	}
	if !strings.Contains(title, "Wool Throw") {
		t.Errorf("title %q missing product name", title)
	}
	if ptype != "product_price_change" {
		t.Errorf("proposal_type = %q, want product_price_change", ptype)
	}
	if pcontent == "" || !strings.Contains(strings.ToLower(pcontent), "mid-tier") {
		t.Errorf("proposal_content should be the rationale, got %q", pcontent)
	}
	if dedup != "product:7" {
		t.Errorf("dedup_key = %q, want product:7", dedup)
	}
	var target map[string]any
	json.Unmarshal([]byte(ptargetJSON), &target)
	if got, _ := target["proposed_price"].(float64); got != 24.0 {
		t.Errorf("target.proposed_price = %v, want 24.0", target["proposed_price"])
	}
	if srcs, _ := target["sources"].([]any); len(srcs) != 3 {
		t.Errorf("target.sources should be 3 entries, got %v", target["sources"])
	}
}

// TestProduceRecommendation_TooThinGrounding refuses to write when the
// model offers fewer than 3 sources. Same threshold the cadence-mode
// skill enforces (out.Sources < 3 is a no_proposal skip there).
func TestProduceRecommendation_TooThinGrounding(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	store, _ := productStore(t, map[string]any{"id": 1, "name": "X", "regular_price": "10.00"})
	tool := &ProduceRecommendationTool{DB: db, MCP: store}
	input, _ := json.Marshal(produceRecommendationInput{
		ProductID: 1, ProposedPrice: 9, Rationale: "ok",
		Sources: []pricingSource{
			{Retailer: "A", Price: 9}, {Retailer: "B", Price: 9},
		},
	})
	if _, err := tool.Execute(context.Background(), input); err == nil {
		t.Errorf("expected error for thin grounding, got nil")
	}
}

// TestProduceRecommendation_SingleRetailerRejected refuses to write when
// all sources share one retailer — the Madewell-sunglasses case. Three
// entries clear the count floor but collapse to a single source.
func TestProduceRecommendation_SingleRetailerRejected(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	store, _ := productStore(t, map[string]any{"id": 1, "name": "Solina Oval Sunglasses", "regular_price": "90.00"})
	tool := &ProduceRecommendationTool{DB: db, MCP: store}
	input, _ := json.Marshal(produceRecommendationInput{
		ProductID: 1, ProposedPrice: 84, Rationale: "comps lower",
		Sources: []pricingSource{
			{Retailer: "Madewell", Price: 75, URL: "https://madewell.com/a"},
			{Retailer: "Madewell", Price: 88, URL: "https://madewell.com/b"},
			{Retailer: "Madewell", Price: 98, URL: "https://madewell.com/c"},
		},
	})
	_, err := tool.Execute(context.Background(), input)
	if err == nil {
		t.Fatalf("expected single-retailer rejection, got nil")
	}
	if !strings.Contains(err.Error(), "distinct retailer") {
		t.Errorf("err should name the distinct-retailer rule, got: %v", err)
	}
}

// TestProduceRecommendation_NoOpRejected refuses a proposal whose price
// doesn't move — mirrors the cadence-mode no-change skip the chat path
// previously lacked.
func TestProduceRecommendation_NoOpRejected(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	store, _ := productStore(t, map[string]any{"id": 1, "name": "X", "regular_price": "90.00"})
	tool := &ProduceRecommendationTool{DB: db, MCP: store}
	input, _ := json.Marshal(produceRecommendationInput{
		ProductID: 1, ProposedPrice: 90, Rationale: "hold",
		Sources: []pricingSource{
			{Retailer: "Madewell", Price: 88}, {Retailer: "Everlane", Price: 92}, {Retailer: "J.Crew", Price: 90},
		},
	})
	if _, err := tool.Execute(context.Background(), input); err == nil {
		t.Errorf("expected no-op rejection, got nil")
	}
}

// TestProduceRecommendation_StepCap mirrors the cadence-mode ±25% guard.
func TestProduceRecommendation_StepCap(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	store, _ := productStore(t, map[string]any{"id": 1, "name": "X", "regular_price": "10.00"})
	tool := &ProduceRecommendationTool{DB: db, MCP: store}
	input, _ := json.Marshal(produceRecommendationInput{
		ProductID:     1,
		ProposedPrice: 20, // +100% change
		Rationale:     "out of range",
		Sources: []pricingSource{
			{Retailer: "A", Price: 20}, {Retailer: "B", Price: 20}, {Retailer: "C", Price: 20},
		},
	})
	if _, err := tool.Execute(context.Background(), input); err == nil {
		t.Errorf("expected step-cap error, got nil")
	}
}

// recommendationInput is a model call with enough grounding to reach the
// price checks. extra holds further JSON members, each followed by a comma.
func recommendationInput(proposed float64, extra string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"product_id":7,%s"proposed_price":%g,"rationale":"Comparable listings.",
		"sources":[{"retailer":"Brooklinen","price":22},{"retailer":"Parachute","price":25},{"retailer":"Boll & Branch","price":26}]}`,
		extra, proposed))
}

// pricedProduct is a fake store record for product 7, with fields laid over
// a simple product at 100.
func pricedProduct(t *testing.T, fields map[string]any) *mcp.Client {
	t.Helper()
	record := map[string]any{"id": 7, "name": "Wool Throw", "sku": "WT-001", "type": "simple", "regular_price": "100.00"}
	for k, v := range fields {
		record[k] = v
	}
	client, _ := productStore(t, record)
	return client
}

// storedTarget decodes the only proposal's target.
func storedTarget(t *testing.T, db *sql.DB) map[string]any {
	t.Helper()
	var raw string
	if err := db.QueryRow(`SELECT proposal_target FROM issues`).Scan(&raw); err != nil {
		t.Fatalf("read target: %v", err)
	}
	var target map[string]any
	if err := json.Unmarshal([]byte(raw), &target); err != nil {
		t.Fatalf("decode target: %v", err)
	}
	return target
}

func TestProduceRecommendation_UsesStorePrice(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, nil)}

	_, err := tool.Execute(context.Background(), recommendationInput(60, `"current_price":63,`))
	if err == nil || !strings.Contains(err.Error(), "exceeds ±25%") {
		t.Fatalf("err = %v, want the step cap measured from the store price", err)
	}
	assertNothingWritten(t, db)
}

func TestProduceRecommendation_TargetShape(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	tool := &ProduceRecommendationTool{DB: db, Currency: "EUR", MCP: pricedProduct(t, map[string]any{
		"sale_price":         "80",
		"image_url":          "https://shop.example/throw.png",
		"image_alt":          "A wool throw",
		"cost_of_goods_sold": map[string]any{"total_value": 40},
	})}
	input := json.RawMessage(`{"product_id":7,"proposed_price":90,"rationale":"Comparable listings.",
		"product_name":"Someone Else","product_sku":"OTHER","currency":"GBP",
		"sources":[
			{"retailer":"Brooklinen","url":"https://brooklinen.example/a","title":"Waffle Throw","price":88},
			{"retailer":"Parachute","title":"  ","price":92},
			{"retailer":"Boll & Branch","price":95}]}`)

	if _, err := tool.Execute(context.Background(), input); err != nil {
		t.Fatalf("execute: %v", err)
	}
	source := func(url, retailer, comparable string, price float64) map[string]any {
		return map[string]any{"url": url, "retailer": retailer, "comparable_product": comparable,
			"observed_price": price, "currency": "EUR"}
	}
	want := map[string]any{
		"product_id":             float64(7),
		"product_name":           "Wool Throw",
		"product_sku":            "WT-001",
		"image_url":              "https://shop.example/throw.png",
		"image_alt":              "A wool throw",
		"currency":               "EUR",
		"previous_price":         float64(100),
		"proposed_price":         float64(90),
		"regular_price":          "90.00",
		"target_field":           "regular_price",
		"regular_price_observed": "100.00",
		"sale_price_observed":    "80.00",
		"percent_change":         float64(-10),
		"direction":              "decrease",
		"sources": []any{
			source("https://brooklinen.example/a", "Brooklinen", "Waffle Throw", 88),
			source("", "Parachute", "Parachute", 92),
			source("", "Boll & Branch", "Boll & Branch", 95),
		},
	}
	if got := storedTarget(t, db); !reflect.DeepEqual(got, want) {
		t.Errorf("target = %#v\nwant %#v", got, want)
	}
}

func TestProduceRecommendation_Baseline(t *testing.T) {
	cases := []struct {
		name     string
		field    string
		sale     string
		want     float64
		wantSale any
	}{
		{"sale target with a sale price", "sale_price", "80.00", 80, "80.00"},
		{"sale target without one", "sale_price", "", 100, nil},
		{"regular target with a sale price", "regular_price", "80.00", 100, "80.00"},
		{"field is trimmed", " sale_price ", "80.00", 80, "80.00"},
		{"no field means regular", "", "80.00", 100, "80.00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, map[string]any{"sale_price": tc.sale})}

			extra := fmt.Sprintf(`"target_field":%q,`, tc.field)
			if _, err := tool.Execute(context.Background(), recommendationInput(90, extra)); err != nil {
				t.Fatalf("execute: %v", err)
			}
			target := storedTarget(t, db)
			if got := target["previous_price"]; got != tc.want {
				t.Errorf("previous_price = %v, want %v", got, tc.want)
			}
			if got := target["sale_price_observed"]; got != tc.wantSale {
				t.Errorf("sale_price_observed = %v, want %v", got, tc.wantSale)
			}
		})
	}
}

func TestProduceRecommendation_UnknownTargetField(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, nil)}

	_, err := tool.Execute(context.Background(), recommendationInput(90, `"target_field":"msrp",`))
	if err == nil || !strings.Contains(err.Error(), "target_field") {
		t.Fatalf("err = %v, want an invalid target_field error", err)
	}
	assertNothingWritten(t, db)
}

func TestProduceRecommendation_RefusesParentProducts(t *testing.T) {
	cases := map[string]map[string]any{
		"variable":   {"type": "variable"},
		"grouped":    {"type": "grouped"},
		"blank":      {"regular_price": ""},
		"zero":       {"regular_price": "0"},
		"negative":   {"regular_price": "-5"},
		"not number": {"regular_price": "call us"},
		"NaN":        {"regular_price": "NaN"},
		"infinite":   {"regular_price": "Inf"},
	}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, fields)}

			_, err := tool.Execute(context.Background(), recommendationInput(90, ""))
			if err == nil || !strings.Contains(err.Error(), "has no price of its own") {
				t.Fatalf("err = %v, want a no-own-price error", err)
			}
			assertNothingWritten(t, db)
		})
	}
}

func TestProduceRecommendation_BelowCost(t *testing.T) {
	cost := func(v float64) map[string]any {
		return map[string]any{"cost_of_goods_sold": map[string]any{"total_value": v}}
	}
	db := newTestDB(t)
	ensureAgent(t, db, "pricing")
	tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, cost(95))}

	_, err := tool.Execute(context.Background(), recommendationInput(90, ""))
	if err == nil || !strings.Contains(err.Error(), "below cost") {
		t.Fatalf("err = %v, want a below-cost error", err)
	}
	assertNothingWritten(t, db)

	tool.MCP = pricedProduct(t, cost(0))
	if _, err := tool.Execute(context.Background(), recommendationInput(90, "")); err != nil {
		t.Fatalf("a cost of 0 sets no floor, got: %v", err)
	}
}

func TestProduceRecommendation_WritesNothingOnFailure(t *testing.T) {
	failing := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return nil, errors.New("store unavailable")
		},
	})
	for name, client := range map[string]*mcp.Client{"nil client": nil, "failing fetch": failing} {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: client}

			if _, err := tool.Execute(context.Background(), recommendationInput(90, "")); err == nil {
				t.Fatal("expected error, got nil")
			}
			assertNothingWritten(t, db)
		})
	}
}

// get_product is shared with the Marketing agent, so the cost stays out of
// what the model reads.
func TestGetProduct_OmitsCost(t *testing.T) {
	tool := &GetProductTool{MCP: pricedProduct(t, map[string]any{
		"cost_of_goods_sold": map[string]any{"total_value": 41.5},
	})}

	out, err := tool.Execute(context.Background(), json.RawMessage(`{"id":7}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(out, "cost_of_goods_sold") || strings.Contains(out, "41.5") {
		t.Errorf("get_product output carries the cost: %s", out)
	}
	if !strings.Contains(out, `"type":"simple"`) {
		t.Errorf("get_product output lacks the product type: %s", out)
	}
}

// A proposal keeps the sale price below the regular price.
func TestProduceRecommendation_RefusesPricesOutOfOrder(t *testing.T) {
	cases := []struct {
		name     string
		field    string
		sale     string
		proposed float64
		wantErr  string
	}{
		{"regular below the sale price", "regular_price", "90.00", 85, "target_field: sale_price"},
		{"regular at the sale price", "regular_price", "90.00", 90, "target_field: sale_price"},
		{"sale above the regular price", "sale_price", "90.00", 105, "below the regular price"},
		{"sale at the regular price", "sale_price", "90.00", 100, "below the regular price"},
		{"sale that rounds to the regular price", "sale_price", "90.00", 99.996, "below the regular price"},
		{"first sale above the regular price", "sale_price", "", 110, "below the regular price"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, map[string]any{"sale_price": tc.sale})}

			extra := fmt.Sprintf(`"target_field":%q,`, tc.field)
			_, err := tool.Execute(context.Background(), recommendationInput(tc.proposed, extra))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
			}
			assertNothingWritten(t, db)
		})
	}
}

func TestProduceRecommendation_AcceptsPricesInOrder(t *testing.T) {
	cases := []struct {
		field    string
		proposed float64
		want     string
	}{
		{"sale_price", 85, "85.00"},
		{"regular_price", 95, "95.00"},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, map[string]any{"sale_price": "90.00"})}

			extra := fmt.Sprintf(`"target_field":%q,`, tc.field)
			if _, err := tool.Execute(context.Background(), recommendationInput(tc.proposed, extra)); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if got := storedTarget(t, db)["regular_price"]; got != tc.want {
				t.Errorf("value to write = %v, want %v", got, tc.want)
			}
		})
	}
}

// The checks apply to the price in cents, which is what gets written.
func TestProduceRecommendation_ChecksRoundedPrice(t *testing.T) {
	cases := []struct {
		name     string
		fields   map[string]any
		proposed float64
		wantErr  string
	}{
		{"no-op", map[string]any{"regular_price": "5.00"}, 5.004, "no-op"},
		{"below cost", map[string]any{
			"regular_price":      "14.00",
			"cost_of_goods_sold": map[string]any{"total_value": 12.344},
		}, 12.344, "below cost"},
		{"rounds to zero", nil, 0.004, "proposed_price must be > 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, tc.fields)}

			_, err := tool.Execute(context.Background(), recommendationInput(tc.proposed, ""))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
			}
			assertNothingWritten(t, db)
		})
	}

	t.Run("stored in cents", func(t *testing.T) {
		db := newTestDB(t)
		ensureAgent(t, db, "pricing")
		tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, nil)}

		if _, err := tool.Execute(context.Background(), recommendationInput(89.996, "")); err != nil {
			t.Fatalf("execute: %v", err)
		}
		target := storedTarget(t, db)
		if target["proposed_price"] != float64(90) || target["regular_price"] != "90.00" {
			t.Errorf("proposed_price = %v, regular_price = %v, want 90 and \"90.00\"",
				target["proposed_price"], target["regular_price"])
		}
	})
}

// A sale price that isn't below the regular price isn't in effect.
func TestProduceRecommendation_IgnoresInactiveSale(t *testing.T) {
	cases := []struct{ name, field, sale string }{
		{"equal, sale target", "sale_price", "100.00"},
		{"equal, regular target", "regular_price", "100.00"},
		{"higher, sale target", "sale_price", "120.00"},
		{"higher, regular target", "regular_price", "120.00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "pricing")
			tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, map[string]any{"sale_price": tc.sale})}

			extra := fmt.Sprintf(`"target_field":%q,`, tc.field)
			if _, err := tool.Execute(context.Background(), recommendationInput(90, extra)); err != nil {
				t.Fatalf("execute: %v", err)
			}
			target := storedTarget(t, db)
			if target["previous_price"] != float64(100) {
				t.Errorf("previous_price = %v, want the regular price", target["previous_price"])
			}
			if target["sale_price_observed"] != tc.sale {
				t.Errorf("sale_price_observed = %v, want %v", target["sale_price_observed"], tc.sale)
			}
		})
	}
}

// TestWebSearchToolDef asserts the server-tool spec the Pricing agent
// advertises matches the Anthropic shape (type + name + max_uses).
// Pinned here so a future model-version bump or accidental rename
// surfaces in this package, not at run-time when an operator chats.
func TestWebSearchToolDef(t *testing.T) {
	def := WebSearchToolDef
	if def.Type != "web_search_20250305" {
		t.Errorf("type = %q, want web_search_20250305", def.Type)
	}
	if def.Name != "web_search" {
		t.Errorf("name = %q, want web_search", def.Name)
	}
	if def.MaxUses != 4 {
		t.Errorf("max_uses = %d, want 4", def.MaxUses)
	}
}

// TestCurrencySymbol covers the common map + unknown-code passthrough.
func TestCurrencySymbol(t *testing.T) {
	cases := []struct{ in, want string }{
		{"USD", "$"}, {"", "$"}, {"EUR", "€"}, {"GBP", "£"},
		{"JPY", "¥"}, {"CAD", "CA$"}, {"AUD", "A$"},
		{"NOK", "NOK "}, // unknown passthrough
	}
	for _, tc := range cases {
		if got := currencySymbol(tc.in); got != tc.want {
			t.Errorf("currencySymbol(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A stored sale price at or above the regular price isn't in effect.
// Raising the regular price past it would switch it on.
func TestProduceRecommendation_RegularPriceAboveStoredSale(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		db := newTestDB(t)
		ensureAgent(t, db, "pricing")
		tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, map[string]any{"sale_price": "100.00"})}
		_, err := tool.Execute(context.Background(), recommendationInput(110, ""))
		if err == nil {
			t.Fatal("expected a refusal")
		}
		for _, part := range []string{"110.00", "100.00", "stored sale price", "take effect"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q is missing %q", err, part)
			}
		}
	})
	t.Run("below it is allowed", func(t *testing.T) {
		db := newTestDB(t)
		ensureAgent(t, db, "pricing")
		tool := &ProduceRecommendationTool{DB: db, MCP: pricedProduct(t, map[string]any{"sale_price": "100.00"})}
		if _, err := tool.Execute(context.Background(), recommendationInput(95, "")); err != nil {
			t.Fatalf("execute: %v", err)
		}
	})
}
