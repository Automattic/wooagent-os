package tools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp/mcptest"
)

// TestProduceReplyDraft_HappyPath asserts the tool writes an Issue + Run
// pair with the cadence-mode customer_reply_draft shape — title with
// order number + subject, proposal_type=customer_reply_draft, note_type
// preserved in target, body as proposal_content.
func TestProduceReplyDraft_HappyPath(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "sales-support")
	tool := &ProduceReplyDraftTool{DB: db, MCP: orderStore(t, priyaOrder())}

	input, _ := json.Marshal(produceReplyDraftInput{
		OrderID:     4521,
		NoteType:    "refund_apology",
		SubjectHint: "Re: your Linen Napkin order",
		Body:        "Hi Priya, sorry the order arrived damaged. I'd like to refund you for the napkins and send a replacement set out tomorrow. Let me know if that works. — Elizabeth",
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
	if !strings.Contains(title, "#4521") {
		t.Errorf("title %q missing order number", title)
	}
	if !strings.Contains(title, "Linen Napkin") {
		t.Errorf("title %q missing subject hint", title)
	}
	if ptype != "customer_reply_draft" {
		t.Errorf("proposal_type = %q, want customer_reply_draft", ptype)
	}
	if !strings.Contains(pcontent, "sorry the order arrived damaged") {
		t.Errorf("proposal_content should be the reply body, got %q", pcontent)
	}
	if dedup != "order:4521" {
		t.Errorf("dedup_key = %q, want order:4521", dedup)
	}
	var target map[string]any
	json.Unmarshal([]byte(ptargetJSON), &target)
	if target["note_type"] != "refund_apology" {
		t.Errorf("target.note_type = %v, want refund_apology", target["note_type"])
	}
}

// TestProduceReplyDraft_RejectsBadInput covers note_type enum, missing
// order_id, missing body, missing subject_hint.
func TestProduceReplyDraft_RejectsBadInput(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "sales-support")
	client := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-orders/get": func(params map[string]any) (any, error) {
			t.Errorf("store called for input that should be rejected: %v", params)
			return map[string]any{"id": params["id"]}, nil
		},
	})
	tool := &ProduceReplyDraftTool{DB: db, MCP: client}

	cases := []struct {
		name string
		in   produceReplyDraftInput
	}{
		{
			name: "invalid note_type",
			in: produceReplyDraftInput{
				OrderID:     1,
				NoteType:    "bogus",
				SubjectHint: "x",
				Body:        "y",
			},
		},
		{
			name: "missing order_id",
			in: produceReplyDraftInput{
				NoteType:    "shipping_update",
				SubjectHint: "x",
				Body:        "y",
			},
		},
		{
			name: "missing body",
			in: produceReplyDraftInput{
				OrderID:     1,
				NoteType:    "shipping_update",
				SubjectHint: "x",
			},
		},
		{
			name: "missing subject_hint",
			in: produceReplyDraftInput{
				OrderID:  1,
				NoteType: "shipping_update",
				Body:     "y",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input, _ := json.Marshal(tc.in)
			if _, err := tool.Execute(context.Background(), input); err == nil {
				t.Errorf("expected error, got nil")
			}
		})
	}
}

// priyaOrder is the store's record of order 4521.
func priyaOrder() map[string]any {
	return map[string]any{
		"id":             4521,
		"number":         "4521",
		"status":         "completed",
		"total":          "82.00",
		"currency":       "USD",
		"customer_email": "p@example.com",
		"billing_name":   "Priya Kumar",
	}
}

// orderStore is a fake store that answers every order fetch with order.
func orderStore(t *testing.T, order map[string]any) *mcp.Client {
	t.Helper()
	return mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-orders/get": func(map[string]any) (any, error) { return order, nil },
	})
}

const replyDraftInput = `{"order_id":4521,"note_type":"shipping_update","subject_hint":"Your order","body":"Hi Priya, it shipped."}`

// readDraft returns the stored title, description and target of the only
// proposal, plus all three joined as raw text.
func readDraft(t *testing.T, db *sql.DB) (title string, target map[string]any, stored string) {
	t.Helper()
	var description, content, targetJSON string
	if err := db.QueryRow(
		`SELECT title, description, proposal_content, proposal_target FROM issues`,
	).Scan(&title, &description, &content, &targetJSON); err != nil {
		t.Fatalf("read issue: %v", err)
	}
	if err := json.Unmarshal([]byte(targetJSON), &target); err != nil {
		t.Fatalf("decode target: %v", err)
	}
	return title, target, strings.Join([]string{title, description, content, targetJSON}, "\n")
}

func TestProduceReplyDraft_UsesStoreRecord(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "sales-support")
	var sent map[string]any
	client := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-orders/get": func(params map[string]any) (any, error) {
			sent = params
			return priyaOrder(), nil
		},
	})
	input := json.RawMessage(`{
		"order_id": 4521,
		"order_number": "9999",
		"order_status": "refunded",
		"order_total": "999.99",
		"order_currency": "EUR",
		"customer_email": "other@example.test",
		"customer_name": "Someone Else",
		"note_type": "shipping_update",
		"subject_hint": "Your order",
		"body": "Hi Priya, it shipped."
	}`)
	if _, err := (&ProduceReplyDraftTool{DB: db, MCP: client}).Execute(context.Background(), input); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if sent["id"] != float64(4521) {
		t.Errorf("fetched id = %v, want 4521", sent["id"])
	}

	title, target, stored := readDraft(t, db)
	if !strings.Contains(title, "#4521") {
		t.Errorf("title %q missing the order number", title)
	}
	want := map[string]any{
		"order_id":       float64(4521),
		"order_number":   "4521",
		"order_status":   "completed",
		"order_total":    "82.00",
		"order_currency": "USD",
		"order_date":     "",
		"customer_id":    float64(0),
		"customer_email": "p@example.com",
		"customer_name":  "Priya Kumar",
		"line_items":     []any{},
		"note_type":      "shipping_update",
		"subject_hint":   "Your order",
	}
	if !reflect.DeepEqual(target, want) {
		t.Errorf("target = %v, want %v", target, want)
	}
	for _, forbidden := range []string{"9999", "refunded", "999.99", "EUR", "other@example.test", "Someone Else"} {
		if strings.Contains(stored, forbidden) {
			t.Errorf("stored proposal contains %q: %s", forbidden, stored)
		}
	}
}

func TestProduceReplyDraft_NameAndNumberFallbacks(t *testing.T) {
	cases := []struct {
		name     string
		billing  string
		shipping string
		want     string
	}{
		{"billing name", "Priya Kumar", "Sam Lee", "Priya Kumar"},
		{"shipping name", "  ", "Sam Lee", "Sam Lee"},
		{"no name", "", "", "the customer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "sales-support")
			client := orderStore(t, map[string]any{
				"id": 4521, "billing_name": tc.billing, "shipping_name": tc.shipping,
			})
			tool := &ProduceReplyDraftTool{DB: db, MCP: client}
			if _, err := tool.Execute(context.Background(), json.RawMessage(replyDraftInput)); err != nil {
				t.Fatalf("execute: %v", err)
			}
			title, target, _ := readDraft(t, db)
			if target["customer_name"] != tc.want {
				t.Errorf("customer_name = %v, want %q", target["customer_name"], tc.want)
			}
			if !strings.Contains(title, "#4521") {
				t.Errorf("title %q should use the id when the order has no number", title)
			}
		})
	}
}

func TestProduceReplyDraft_ResultHasNoPII(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "sales-support")
	tool := &ProduceReplyDraftTool{DB: db, MCP: orderStore(t, priyaOrder())}
	out, err := tool.Execute(context.Background(), json.RawMessage(replyDraftInput))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, forbidden := range []string{"p@example.com", "Kumar"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("result contains %q: %s", forbidden, out)
		}
	}
}

func TestProduceReplyDraft_WritesNothingOnFailure(t *testing.T) {
	noID := priyaOrder()
	noID["id"] = 0
	otherID := priyaOrder()
	otherID["id"] = 7
	cases := []struct {
		name   string
		client *mcp.Client
	}{
		{"fetch fails", mcptest.New(t, map[string]mcptest.Ability{
			"wooagent-orders/get": func(map[string]any) (any, error) {
				return nil, errors.New("order not found")
			},
		})},
		{"order with id 0", orderStore(t, noID)},
		{"a different order", orderStore(t, otherID)},
		{"no MCP client", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			ensureAgent(t, db, "sales-support")
			tool := &ProduceReplyDraftTool{DB: db, MCP: tc.client}
			_, err := tool.Execute(context.Background(), json.RawMessage(replyDraftInput))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			for _, forbidden := range []string{"p@example.com", "Kumar"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Errorf("error contains %q: %v", forbidden, err)
				}
			}
			var n int
			if err := db.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&n); err != nil {
				t.Fatalf("count issues: %v", err)
			}
			if n != 0 {
				t.Errorf("issues = %d, want 0", n)
			}
		})
	}
}

// TestSalesSupportTools_Definitions sanity-checks tool names.
func TestSalesSupportTools_Definitions(t *testing.T) {
	cases := []struct{ want, got string }{
		{"list_orders", (&ListOrdersTool{}).Definition().Name},
		{"get_order", (&GetOrderTool{}).Definition().Name},
		{"produce_reply_draft", (&ProduceReplyDraftTool{}).Definition().Name},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("name = %q, want %q", tc.got, tc.want)
		}
	}
}

const (
	canaryEmail   = "canary@example.test"
	canarySurname = "CanarySurname"
)

func TestGetOrder_NoCustomerPII(t *testing.T) {
	client := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-orders/get": func(map[string]any) (any, error) {
			return map[string]any{
				"id":             4521,
				"number":         "4521",
				"status":         "processing",
				"customer_email": canaryEmail,
				"billing_name":   "Maria " + canarySurname,
				"shipping_name":  "Maria " + canarySurname,
				"line_items": []map[string]any{
					{"product_id": 7, "name": "Linen Napkin", "quantity": 2},
				},
			}, nil
		},
	})
	out, err := (&GetOrderTool{MCP: client}).Execute(context.Background(), json.RawMessage(`{"id":4521}`))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, forbidden := range []string{canaryEmail, canarySurname, "billing_name", "customer_email"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("result contains %q: %s", forbidden, out)
		}
	}
	for _, want := range []string{`"customer_first_name":"Maria"`, "Linen Napkin"} {
		if !strings.Contains(out, want) {
			t.Errorf("result missing %q: %s", want, out)
		}
	}
}

func TestListOrders_NoCustomerPII(t *testing.T) {
	var sent map[string]any
	client := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-orders/list": func(params map[string]any) (any, error) {
			sent = params
			return map[string]any{"orders": []map[string]any{{
				"id":             4521,
				"number":         "4521",
				"status":         "processing",
				"customer_email": canaryEmail,
				"billing_name":   "Maria " + canarySurname,
			}}}, nil
		},
	})
	input := json.RawMessage(`{"status":"processing","customer_email":"` + canaryEmail + `"}`)
	out, err := (&ListOrdersTool{MCP: client}).Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for _, forbidden := range []string{canaryEmail, canarySurname, "billing_name", "customer_email"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("result contains %q: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, `"number":"4521"`) {
		t.Errorf("result missing the order: %s", out)
	}
	if sent["status"] != "processing" {
		t.Errorf("status not sent to the store: %v", sent)
	}
	if _, ok := sent["customer_email"]; ok {
		t.Errorf("customer_email sent to the store: %v", sent)
	}
}

func TestProduceReplyDraft_StoresOrderDetails(t *testing.T) {
	db := newTestDB(t)
	ensureAgent(t, db, "sales-support")
	order := priyaOrder()
	order["date_created"] = "2026-05-01T10:00:00"
	order["customer_id"] = 37
	order["line_items"] = []map[string]any{
		{"product_id": 12, "name": "Linen Napkin", "quantity": 4, "total": "48.00", "sku": "LN-4"},
	}
	tool := &ProduceReplyDraftTool{DB: db, MCP: orderStore(t, order)}
	out, err := tool.Execute(context.Background(), json.RawMessage(replyDraftInput))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	_, target, _ := readDraft(t, db)
	if target["order_date"] != "2026-05-01T10:00:00" {
		t.Errorf("order_date = %v", target["order_date"])
	}
	if target["customer_id"] != float64(37) {
		t.Errorf("customer_id = %v", target["customer_id"])
	}
	wantItems := []any{map[string]any{
		"product_id": float64(12), "name": "Linen Napkin", "quantity": float64(4), "total": "48.00", "sku": "LN-4",
	}}
	if !reflect.DeepEqual(target["line_items"], wantItems) {
		t.Errorf("line_items = %v, want %v", target["line_items"], wantItems)
	}

	// The stored details are for the board. The tools that read proposals
	// back to the model don't return them.
	var created produceOutput
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	listed, err := (&ListProposalsTool{DB: db}).Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("list_proposals: %v", err)
	}
	got, err := (&GetProposalTool{DB: db}).Execute(context.Background(),
		json.RawMessage(`{"id":"`+created.ProposalID+`"}`))
	if err != nil {
		t.Fatalf("get_proposal: %v", err)
	}
	for _, result := range []string{out, listed, got} {
		for _, detail := range []string{"Linen Napkin", "2026-05-01", "p@example.com", "line_items", "customer_id"} {
			if strings.Contains(result, detail) {
				t.Errorf("tool result carries %q: %s", detail, result)
			}
		}
	}
}
