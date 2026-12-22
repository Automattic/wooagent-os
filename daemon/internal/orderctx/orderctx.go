// Package orderctx holds the order shape read from the store and the
// redaction applied before an order reaches a model. The scheduled Sales
// Support persona and the chat order tools both use it.
//
// Drop-not-substitute: the model gets the customer's first name only,
// never the email or surname. It writes "Hi Maria,…" naturally because
// it has been handed a first name; nothing downstream needs to
// re-hydrate anything because nothing downstream ever saw a placeholder.
package orderctx

import "strings"

// LineItem is one product line on an order.
type LineItem struct {
	ProductID int    `json:"product_id"`
	Name      string `json:"name"`
	Quantity  int    `json:"quantity"`
	Total     string `json:"total"`
	SKU       string `json:"sku"`
}

// Order is the full output of `wooagent-orders/get`. It carries customer
// details, so pass it through Redact before it goes to a model.
type Order struct {
	ID            int        `json:"id"`
	Number        string     `json:"number"`
	Status        string     `json:"status"`
	Total         string     `json:"total"`
	Currency      string     `json:"currency"`
	CustomerID    int        `json:"customer_id"`
	CustomerEmail string     `json:"customer_email"`
	BillingName   string     `json:"billing_name"`
	ShippingName  string     `json:"shipping_name"`
	PaymentMethod string     `json:"payment_method"`
	LineItems     []LineItem `json:"line_items"`
	DateCreated   string     `json:"date_created"`
	DateModified  string     `json:"date_modified"`
}

// SummarizeLineItems is the form line items take on a stored proposal
// target.
func SummarizeLineItems(items []LineItem) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, li := range items {
		out = append(out, map[string]any{
			"product_id": li.ProductID,
			"name":       li.Name,
			"quantity":   li.Quantity,
			"total":      li.Total,
			"sku":        li.SKU,
		})
	}
	return out
}

// PromptOrder is the redacted subset of an order that may be sent to a
// model. It carries no email and no surname, only the first name and the
// order fields needed to compose a reply. Adding a customer field here
// widens what reaches the model provider.
type PromptOrder struct {
	OrderNumber string     `json:"number"`
	OrderID     int        `json:"id"` // numeric fallback when Number is empty
	Status      string     `json:"status"`
	Total       string     `json:"total"`
	Currency    string     `json:"currency"`
	DateCreated string     `json:"date_created"`
	FirstName   string     `json:"customer_first_name"`
	LineItems   []LineItem `json:"line_items"`
}

// Redact builds a PromptOrder from a full order. It does not mutate o.
func Redact(o Order) PromptOrder {
	return PromptOrder{
		OrderNumber: o.Number,
		OrderID:     o.ID,
		Status:      o.Status,
		Total:       o.Total,
		Currency:    o.Currency,
		DateCreated: o.DateCreated,
		FirstName:   FirstName(o.BillingName, o.ShippingName),
		LineItems:   o.LineItems,
	}
}

// FirstName returns the first word of the billing name, or of the
// shipping name when the billing name is blank: "Maria del Carmen
// Rodriguez" → "Maria"; "Anne-Marie Smith" → "Anne-Marie". It returns
// "the customer" when there is no name, or when that word looks like an
// email address.
func FirstName(billing, shipping string) string {
	words := strings.Fields(billing)
	if len(words) == 0 {
		words = strings.Fields(shipping)
	}
	if len(words) == 0 || strings.Contains(words[0], "@") {
		return "the customer"
	}
	return words[0]
}
