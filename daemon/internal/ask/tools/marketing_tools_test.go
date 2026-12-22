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

	"github.com/wooagent-os/wooagent-os/daemon/internal/llm/anthropic"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp/mcptest"
)

// TestProduceDescriptionRewrite_HappyPath asserts that calling the
// produce_description_rewrite tool with a valid 3-variant input writes
// both an Issue row (status=in_review, proposal_type=product_description_rewrite,
// the right target JSON) AND a Run row (trigger=operator-asked,
// status=succeeded, linked to the issue id).
func TestProduceDescriptionRewrite_HappyPath(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "marketing")

	store, _ := productStore(t, map[string]any{
		"id": 42, "name": "Linen Napkin", "sku": "LN-001", "description": "Old description.",
	})
	tool := &ProduceDescriptionRewriteTool{DB: db, MCP: store}
	input, _ := json.Marshal(produceDescriptionRewriteInput{
		ProductID: 42,
		Variants: []rewriteVariant{
			{Body: "Variant A body, woven from European linen for everyday use."},
			{Body: "Variant B body, soft to the touch and made to last."},
			{Body: "Variant C body, simple and durable for the dinner table."},
		},
	})

	out, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var resp produceOutput
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("parse output: %v", err)
	}
	if !resp.OK || resp.ProposalID == "" {
		t.Fatalf("expected ok=true with proposal_id, got %+v", resp)
	}
	if resp.ProposalType != "product_description_rewrite" {
		t.Errorf("proposal_type = %q, want product_description_rewrite", resp.ProposalType)
	}

	// Issue row was written with the right shape.
	var (
		title       string
		persona     string
		status      string
		ptype       string
		pcontent    string
		ptargetJSON string
		dedup       string
	)
	err = db.QueryRow(
		`SELECT title, persona, status, proposal_type, proposal_content, proposal_target, dedup_key
		   FROM issues WHERE id = ?`, resp.ProposalID,
	).Scan(&title, &persona, &status, &ptype, &pcontent, &ptargetJSON, &dedup)
	if err != nil {
		t.Fatalf("read issue: %v", err)
	}
	if !strings.Contains(title, "Linen Napkin") {
		t.Errorf("title %q missing product name", title)
	}
	if persona != "marketing" {
		t.Errorf("persona = %q, want marketing", persona)
	}
	if status != "in_review" {
		t.Errorf("status = %q, want in_review", status)
	}
	if ptype != "product_description_rewrite" {
		t.Errorf("proposal_type = %q, want product_description_rewrite", ptype)
	}
	if !strings.Contains(pcontent, "Variant A body") {
		t.Errorf("proposal_content missing variant A, got %q", pcontent)
	}
	if dedup != "product:42" {
		t.Errorf("dedup_key = %q, want product:42", dedup)
	}
	var target map[string]any
	if err := json.Unmarshal([]byte(ptargetJSON), &target); err != nil {
		t.Fatalf("parse target: %v", err)
	}
	if id, _ := target["product_id"].(float64); int(id) != 42 {
		t.Errorf("target.product_id = %v, want 42", target["product_id"])
	}
	variants, ok := target["variants"].([]any)
	if !ok || len(variants) != 3 {
		t.Errorf("target.variants should be a 3-entry array, got %v", target["variants"])
	}

	// Run row was written with trigger=operator-asked, linked to issue.
	var (
		runPersona string
		runTrigger string
		runStatus  string
		runIssueID string
	)
	err = db.QueryRow(
		`SELECT persona, trigger, status, COALESCE(issue_id, '')
		   FROM runs WHERE issue_id = ?`, resp.ProposalID,
	).Scan(&runPersona, &runTrigger, &runStatus, &runIssueID)
	if err != nil {
		t.Fatalf("read run: %v", err)
	}
	if runTrigger != "operator-asked" {
		t.Errorf("run trigger = %q, want operator-asked", runTrigger)
	}
	if runStatus != "succeeded" {
		t.Errorf("run status = %q, want succeeded", runStatus)
	}
	if runIssueID != resp.ProposalID {
		t.Errorf("run.issue_id = %q, want %q", runIssueID, resp.ProposalID)
	}
}

// TestProduceDescriptionRewrite_RejectsBadInput covers the input
// validation paths — empty variants, wrong variant count, missing
// product id. None of these should write a row.
func TestProduceDescriptionRewrite_RejectsBadInput(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "marketing")
	store, calls := productStore(t, map[string]any{"id": 1, "name": "X"})
	tool := &ProduceDescriptionRewriteTool{DB: db, MCP: store}

	cases := []struct {
		name string
		in   produceDescriptionRewriteInput
	}{
		{
			name: "missing product id",
			in: produceDescriptionRewriteInput{
				Variants: []rewriteVariant{
					{Body: "a"}, {Body: "b"}, {Body: "c"},
				},
			},
		},
		{
			name: "two variants",
			in: produceDescriptionRewriteInput{
				ProductID: 1,
				Variants: []rewriteVariant{
					{Body: "a"}, {Body: "b"},
				},
			},
		},
		{
			name: "empty body",
			in: produceDescriptionRewriteInput{
				ProductID: 1,
				Variants: []rewriteVariant{
					{Body: "a"}, {Body: ""}, {Body: "c"},
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input, _ := json.Marshal(tc.in)
			if _, err := tool.Execute(context.Background(), input); err == nil {
				t.Errorf("expected error, got nil")
			}
			var n int
			db.QueryRow(`SELECT count(*) FROM issues WHERE persona = 'marketing'`).Scan(&n)
			if n != 0 {
				t.Errorf("issue table should be empty after failed validation, got %d rows", n)
			}
			if len(*calls) != 0 {
				t.Errorf("store called for input that should be rejected: %v", *calls)
			}
		})
	}
}

// TestProduceSocialPost_HappyPath covers the social_post variant.
// Same writer underneath as launch_copy, so one test exercises the
// happy-path shape; launch_copy gets a smoke test below.
func TestProduceSocialPost_HappyPath(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "marketing")
	store, _ := productStore(t,
		map[string]any{"id": 1, "name": "Linen Napkin", "sku": "LN-001"},
		map[string]any{"id": 2, "name": "Wool Throw", "sku": "WT-001"},
	)
	tool := &ProduceSocialPostTool{DB: db, MCP: store}

	input, _ := json.Marshal(produceSocialPostInput{
		TargetProducts: []productTarget{{ID: 1}, {ID: 2}},
		Body:           "A set for cozy mornings.",
	})
	out, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var resp produceOutput
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("parse output: %v", err)
	}
	if resp.ProposalType != "social_post" {
		t.Errorf("proposal_type = %q, want social_post", resp.ProposalType)
	}
	var title, dedup string
	db.QueryRow(`SELECT title, dedup_key FROM issues WHERE id = ?`, resp.ProposalID).Scan(&title, &dedup)
	if !strings.Contains(title, "Linen Napkin") || !strings.Contains(title, "Wool Throw") {
		t.Errorf("title %q missing product names", title)
	}
	if dedup != "social_post:products:1,2" {
		t.Errorf("dedup_key = %q, want social_post:products:1,2", dedup)
	}
}

// TestProduceLaunchCopy_Smoke confirms the launch_copy tool writes with
// the correct proposal_type / dedup namespace. Coverage of the shared
// validation path is in the social_post / description_rewrite tests.
func TestProduceLaunchCopy_Smoke(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "marketing")
	store, _ := productStore(t, map[string]any{"id": 7, "name": "Holiday Towel"})
	tool := &ProduceLaunchCopyTool{DB: db, MCP: store}
	input, _ := json.Marshal(produceSocialPostInput{
		TargetProducts: []productTarget{{ID: 7}},
		Body:           "Soft and warm for cold mornings.",
	})
	out, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	var resp produceOutput
	json.Unmarshal([]byte(out), &resp)
	var ptype, dedup string
	db.QueryRow(`SELECT proposal_type, dedup_key FROM issues WHERE id = ?`, resp.ProposalID).Scan(&ptype, &dedup)
	if ptype != "launch_copy" {
		t.Errorf("proposal_type = %q, want launch_copy", ptype)
	}
	if dedup != "launch_copy:products:7" {
		t.Errorf("dedup_key = %q, want launch_copy:products:7", dedup)
	}
}

// TestMarketingTools_Definitions sanity-checks that each tool advertises
// the expected name. Cheap insurance against accidental renames.
func TestMarketingTools_Definitions(t *testing.T) {
	cases := []struct {
		want string
		got  string
	}{
		{"list_products", (&ListProductsTool{}).Definition().Name},
		{"get_product", (&GetProductTool{}).Definition().Name},
		{"produce_description_rewrite", (&ProduceDescriptionRewriteTool{}).Definition().Name},
		{"produce_social_post", (&ProduceSocialPostTool{}).Definition().Name},
		{"produce_launch_copy", (&ProduceLaunchCopyTool{}).Definition().Name},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("tool name = %q, want %q", tc.got, tc.want)
		}
	}
}

// productStore is a fake store holding records, each with an int "id". The
// returned slice collects the id of every product fetch.
func productStore(t *testing.T, records ...map[string]any) (*mcp.Client, *[]int) {
	t.Helper()
	calls := &[]int{}
	client := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(params map[string]any) (any, error) {
			id, _ := params["id"].(float64)
			*calls = append(*calls, int(id))
			for _, r := range records {
				if r["id"] == int(id) {
					return r, nil
				}
			}
			return nil, errors.New("product not found")
		},
	})
	return client, calls
}

const rewriteInput = `{"product_id":42,"variants":[{"body":"a"},{"body":"b"},{"body":"c"}]}`

func TestProduceDescriptionRewrite_UsesStoreRecord(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "marketing")
	store, calls := productStore(t, map[string]any{
		"id":          42,
		"name":        "Linen Napkin",
		"sku":         "LN-001",
		"description": "Old description.",
		"image_url":   "https://shop.example/napkin.png",
		"image_alt":   "A folded napkin",
	})
	input := json.RawMessage(`{
		"product_id": 42,
		"product_name": "Other Product",
		"product_sku": "OTHER-9",
		"previous": "Made-up description.",
		"image_url": "https://other.example/x.png",
		"image_alt": "Other alt",
		"variants": [{"body":"a"},{"body":"b"},{"body":"c"}]
	}`)
	if _, err := (&ProduceDescriptionRewriteTool{DB: db, MCP: store}).Execute(context.Background(), input); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !reflect.DeepEqual(*calls, []int{42}) {
		t.Errorf("fetched ids = %v, want [42]", *calls)
	}

	title, target, stored := readDraft(t, db)
	if title != "Product description rewrite · Linen Napkin" {
		t.Errorf("title = %q", title)
	}
	want := map[string]any{
		"product_id":   float64(42),
		"product_name": "Linen Napkin",
		"product_sku":  "LN-001",
		"previous":     "Old description.",
		"image_url":    "https://shop.example/napkin.png",
		"image_alt":    "A folded napkin",
		"variants": []any{
			map[string]any{"body": "a"}, map[string]any{"body": "b"}, map[string]any{"body": "c"},
		},
	}
	if !reflect.DeepEqual(target, want) {
		t.Errorf("target = %v, want %v", target, want)
	}
	for _, forbidden := range []string{"Other Product", "OTHER-9", "Made-up", "other.example", "Other alt"} {
		if strings.Contains(stored, forbidden) {
			t.Errorf("stored proposal contains %q: %s", forbidden, stored)
		}
	}
}

// copyTools builds each copy tool, keyed by the proposal kind it writes.
func copyTools(db *sql.DB, store *mcp.Client) map[string]anthropic.ToolHandler {
	return map[string]anthropic.ToolHandler{
		"social_post": &ProduceSocialPostTool{DB: db, MCP: store},
		"launch_copy": &ProduceLaunchCopyTool{DB: db, MCP: store},
	}
}

func TestProduceMarketingCopy_UsesStoreRecord(t *testing.T) {
	for kind, label := range map[string]string{"social_post": "Social post", "launch_copy": "Launch copy"} {
		t.Run(kind, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "marketing")
			store, _ := productStore(t,
				map[string]any{"id": 1, "name": "Linen Napkin", "sku": "LN-001"},
				map[string]any{"id": 2, "name": "Wool Throw", "sku": "WT-001"},
			)
			input := json.RawMessage(`{
				"target_products": [
					{"id": 2, "name": "Other Product", "sku": "OTHER-9"},
					{"id": 1, "name": "Another", "sku": "OTHER-8"}
				],
				"body": "A set for cozy mornings."
			}`)
			if _, err := copyTools(db, store)[kind].Execute(context.Background(), input); err != nil {
				t.Fatalf("execute: %v", err)
			}

			title, target, stored := readDraft(t, db)
			if want := label + " · Wool Throw, Linen Napkin"; title != want {
				t.Errorf("title = %q, want %q", title, want)
			}
			want := map[string]any{
				"target_products": []any{
					map[string]any{"id": float64(2), "name": "Wool Throw", "sku": "WT-001"},
					map[string]any{"id": float64(1), "name": "Linen Napkin", "sku": "LN-001"},
				},
				"body": "A set for cozy mornings.",
				"kind": kind,
			}
			if !reflect.DeepEqual(target, want) {
				t.Errorf("target = %v, want %v", target, want)
			}
			for _, forbidden := range []string{"Other", "Another", "OTHER"} {
				if strings.Contains(stored, forbidden) {
					t.Errorf("stored proposal contains %q: %s", forbidden, stored)
				}
			}
		})
	}
}

func TestProduceMarketingCopy_ProductLimit(t *testing.T) {
	var records []map[string]any
	for id := 1; id <= 11; id++ {
		records = append(records, map[string]any{"id": id, "name": fmt.Sprintf("Product %d", id)})
	}
	input := func(n int) json.RawMessage {
		in := produceSocialPostInput{Body: "Body."}
		for id := 1; id <= n; id++ {
			in.TargetProducts = append(in.TargetProducts, productTarget{ID: id})
		}
		raw, _ := json.Marshal(in)
		return raw
	}
	for _, kind := range []string{"social_post", "launch_copy"} {
		t.Run(kind, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "marketing")
			store, calls := productStore(t, records...)
			tool := copyTools(db, store)[kind]

			_, err := tool.Execute(context.Background(), input(11))
			if err == nil || !strings.Contains(err.Error(), "at most 10") {
				t.Errorf("11 products: err = %v, want one containing %q", err, "at most 10")
			}
			if len(*calls) != 0 {
				t.Errorf("11 products: store called: %v", *calls)
			}
			assertNothingWritten(t, db)

			if _, err := tool.Execute(context.Background(), input(10)); err != nil {
				t.Fatalf("10 products: %v", err)
			}
			if len(*calls) != 10 {
				t.Errorf("10 products: fetched %d, want 10", len(*calls))
			}
			if !strings.Contains(string(tool.Definition().InputSchema), `"maxItems": 10`) {
				t.Errorf("schema does not state the limit: %s", tool.Definition().InputSchema)
			}
		})
	}
}

// A bad product anywhere in the list is rejected before the first fetch.
func TestProduceMarketingCopy_ValidatesBeforeFetching(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "marketing")
	store, calls := productStore(t, map[string]any{"id": 1, "name": "X"})
	for kind, tool := range copyTools(db, store) {
		for _, input := range []string{
			`{"target_products":[],"body":"Body."}`,
			`{"target_products":[{"id":1},{"id":0}],"body":"Body."}`,
			`{"target_products":[{"id":1}],"body":" "}`,
		} {
			if _, err := tool.Execute(context.Background(), json.RawMessage(input)); err == nil {
				t.Errorf("%s %s: expected error, got nil", kind, input)
			}
		}
	}
	if len(*calls) != 0 {
		t.Errorf("store called for input that should be rejected: %v", *calls)
	}
	assertNothingWritten(t, db)
}

func TestProduceMarketing_WritesNothingOnFailure(t *testing.T) {
	failing := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return nil, errors.New("store unavailable")
		},
	})
	empty := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return map[string]any{}, nil
		},
	})
	wrong := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return map[string]any{"id": 99, "name": "Something else"}, nil
		},
	})
	onlyFirst, _ := productStore(t, map[string]any{"id": 42, "name": "Linen Napkin"})

	const oneProduct = `{"target_products":[{"id":42}],"body":"Body."}`
	const twoProducts = `{"target_products":[{"id":42},{"id":43}],"body":"Body."}`
	stores := map[string]*mcp.Client{
		"nil client":    nil,
		"failing fetch": failing,
		"no product":    empty,
		"wrong product": wrong,
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "marketing")
			rewrite := &ProduceDescriptionRewriteTool{DB: db, MCP: store}
			if _, err := rewrite.Execute(context.Background(), json.RawMessage(rewriteInput)); err == nil {
				t.Errorf("description rewrite: expected error, got nil")
			}
			for kind, tool := range copyTools(db, store) {
				if _, err := tool.Execute(context.Background(), json.RawMessage(oneProduct)); err == nil {
					t.Errorf("%s: expected error, got nil", kind)
				}
			}
			assertNothingWritten(t, db)
		})
	}
	t.Run("second of two products fails", func(t *testing.T) {
		db := newTestDB(t)
		ensureAgent(t, db, "marketing")
		for kind, tool := range copyTools(db, onlyFirst) {
			_, err := tool.Execute(context.Background(), json.RawMessage(twoProducts))
			if err == nil || !strings.Contains(err.Error(), "43") {
				t.Errorf("%s: err = %v, want one naming product 43", kind, err)
			}
		}
		assertNothingWritten(t, db)
	})
}

func TestProduceMarketing_BlankStoreName(t *testing.T) {
	store, _ := productStore(t, map[string]any{"id": 42, "name": "  "})
	cases := map[string]struct {
		tool  func(*sql.DB) anthropic.ToolHandler
		input string
		title string
	}{
		"description rewrite": {
			func(db *sql.DB) anthropic.ToolHandler { return &ProduceDescriptionRewriteTool{DB: db, MCP: store} },
			rewriteInput,
			"Product description rewrite · product #42",
		},
		"social post": {
			func(db *sql.DB) anthropic.ToolHandler { return &ProduceSocialPostTool{DB: db, MCP: store} },
			`{"target_products":[{"id":42}],"body":"Body."}`,
			"Social post · product #42",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "marketing")
			if _, err := tc.tool(db).Execute(context.Background(), json.RawMessage(tc.input)); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if title, _, _ := readDraft(t, db); title != tc.title {
				t.Errorf("title = %q, want %q", title, tc.title)
			}
		})
	}
}

func assertNothingWritten(t *testing.T, db *sql.DB) {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT (SELECT count(*) FROM issues) + (SELECT count(*) FROM runs)`).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if n != 0 {
		t.Errorf("wrote %d rows, want none", n)
	}
}

func TestCallAskAbility_LongStoreErrorIsShortened(t *testing.T) {
	c := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return nil, errors.New(strings.Repeat("x", 1<<20))
		},
	})

	err := callAskAbility(context.Background(), c, "wooagent-products/get", nil, nil)

	if err == nil || len(err.Error()) >= 1000 {
		t.Errorf("want an error under 1000 characters, got %d", len(fmt.Sprint(err)))
	}
}
