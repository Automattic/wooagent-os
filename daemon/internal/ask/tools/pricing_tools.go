package tools

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/wooagent-os/wooagent-os/daemon/internal/llm/anthropic"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
)

// WebSearchToolDef is the Anthropic server-managed web_search tool spec
// the Pricing chat-mode agent advertises to the model. Anthropic executes
// the search server-side; results return inline with the assistant's
// response. Wired via AskAgent.ServerTools, not the local-handler Tools
// array — see `daemon/internal/httpapi/handlers_ask.go`.
//
// MaxUses mirrors the cadence-mode Pricing persona's cap of 4: enough
// breathing room for one search to come back thin without forcing a
// no-grounding skip.
var WebSearchToolDef = anthropic.ToolDef{
	Type:    "web_search_20250305",
	Name:    "web_search",
	MaxUses: 4,
}

// --------------------------------------------------------- produce_recommendation

// ProduceRecommendationTool writes a Pricing price-change proposal to
// the board, with the target shape the cadence-mode `pricing-benchmark`
// skill produces. The model supplies the product id, proposed_price,
// rationale, and sources in chat (after a `web_search` sequence); the
// product details and the price being changed are read from the store.
type ProduceRecommendationTool struct {
	DB       *sql.DB
	MCP      *mcp.Client
	Currency string
}

type produceRecommendationInput struct {
	ProductID     int             `json:"product_id"`
	ProposedPrice float64         `json:"proposed_price"`
	Rationale     string          `json:"rationale"`
	Sources       []pricingSource `json:"sources"`
	// TargetField names which price column the operator is targeting:
	// "regular_price" (default) or "sale_price". Surfaced in the proposal
	// title for clarity.
	TargetField string `json:"target_field,omitempty"`
}

// pricingSource is one comparable as the model reports it: at least 3
// entries with a retailer and an observed price.
type pricingSource struct {
	Retailer string  `json:"retailer"`
	URL      string  `json:"url,omitempty"`
	Title    string  `json:"title,omitempty"`
	Price    float64 `json:"price"`
}

// storedSource is one comparable as stored on the proposal, with the keys
// the board reads. URL is always present: the board skips a source without
// one.
type storedSource struct {
	URL               string  `json:"url"`
	Retailer          string  `json:"retailer"`
	ComparableProduct string  `json:"comparable_product"`
	ObservedPrice     float64 `json:"observed_price"`
	Currency          string  `json:"currency"`
}

func (h *ProduceRecommendationTool) Definition() anthropic.ToolDef {
	return anthropic.ToolDef{
		Name: "produce_recommendation",
		Description: "Create a price-change proposal on the board. Call this " +
			"after `get_product` (to resolve product_id) and a `web_search` " +
			"sequence that produced at least 3 mid-tier comparables. `sources` " +
			"must contain ≥3 entries with retailer + observed price, spanning at " +
			"least 2 different retailers (nine SKUs from one retailer is one " +
			"source, not a benchmark); thinner grounding means decline in chat, " +
			"don't call this tool. The name, SKU and current price are filled in " +
			"from the store, and the currency from WooAgent's setting. " +
			"target_field chooses which price changes; " +
			"proposed_price must differ from that price and stay within 25% of it. " +
			"A sale price must be below the regular price, and a regular price above " +
			"any current sale price. " +
			"Products with variations and grouped products can't be priced here. " +
			"`rationale` explains the recommendation in 2-4 sentences. Returns " +
			"proposal_id; surface as [proposal #<id>] in your one-line chat receipt.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"product_id":     { "type": "integer" },
				"proposed_price": { "type": "number" },
				"rationale":      { "type": "string" },
				"target_field":   { "type": "string", "enum": ["regular_price", "sale_price"], "default": "regular_price" },
				"sources": {
					"type": "array",
					"minItems": 3,
					"items": {
						"type": "object",
						"properties": {
							"retailer": { "type": "string" },
							"url":      { "type": "string" },
							"title":    { "type": "string" },
							"price":    { "type": "number" }
						},
						"required": ["retailer", "price"]
					}
				}
			},
			"required": ["product_id", "proposed_price", "rationale", "sources"]
		}`),
	}
}

func (h *ProduceRecommendationTool) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	if h.DB == nil {
		return "", errors.New("produce_recommendation: DB not configured")
	}
	if h.MCP == nil {
		return "", errors.New("produce_recommendation: MCP client not configured")
	}
	var in produceRecommendationInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", fmt.Errorf("invalid input: %w", err)
	}
	if in.ProductID <= 0 {
		return "", errors.New("product_id is required (call get_product first to resolve)")
	}
	if strings.TrimSpace(in.Rationale) == "" {
		return "", errors.New("rationale is required")
	}
	if len(in.Sources) < 3 {
		return "", fmt.Errorf("sources must contain at least 3 entries (got %d)", len(in.Sources))
	}
	for i, s := range in.Sources {
		if strings.TrimSpace(s.Retailer) == "" {
			return "", fmt.Errorf("sources[%d].retailer is empty", i)
		}
		if s.Price <= 0 {
			return "", fmt.Errorf("sources[%d].price must be > 0", i)
		}
	}
	// Distinct-retailer floor — mirrors the cadence-mode persona. Many
	// comparables from a single retailer (e.g. nine Madewell SKUs) are one
	// source, not a benchmark; require at least two different retailers.
	if n := distinctSources(in.Sources); n < 2 {
		return "", fmt.Errorf("sources span only %d distinct retailer(s); need at least 2 different retailers (got %d entries)", n, len(in.Sources))
	}
	// Round to cents once, so every check applies to the value that gets
	// written.
	proposed := math.Round(in.ProposedPrice*100) / 100
	if proposed <= 0 {
		return "", errors.New("proposed_price must be > 0")
	}
	targetField := strings.TrimSpace(in.TargetField)
	switch targetField {
	case "":
		targetField = "regular_price"
	case "regular_price", "sale_price":
	default:
		return "", fmt.Errorf("invalid target_field %q (expected regular_price or sale_price)", targetField)
	}

	p, err := fetchProduct(ctx, h.MCP, in.ProductID)
	if err != nil {
		return "", err
	}
	regular, ok := usablePrice(p.RegularPrice)
	if !ok || p.Type == "variable" || p.Type == "grouped" {
		return "", fmt.Errorf("product %d (type %q) has no price of its own, so it can't be priced from chat", p.ID, p.Type)
	}
	sale, hasSale := usablePrice(p.SalePrice)
	// WooCommerce applies a sale price only when it's below the regular price.
	onSale := hasSale && sale < regular
	previous := regular
	if targetField == "sale_price" && onSale {
		previous = sale
	}

	if cost := p.CostOfGoodsSold.TotalValue; cost > 0 && proposed < cost {
		return "", fmt.Errorf("proposed_price %.2f is below cost of goods %.2f", proposed, cost)
	}
	// Match the cadence-mode 25% step cap — defense in depth so a runaway
	// model can't land a wildly out-of-range proposal.
	pct := ((proposed - previous) / previous) * 100.0
	if math.IsNaN(pct) || math.IsInf(pct, 0) || math.Abs(pct) > 25.0+0.01 {
		return "", fmt.Errorf("percent_change %.2f exceeds ±25%% step cap", pct)
	}
	// No-op floor — mirrors the cadence-mode no-change skip. A proposal
	// that rounds to +0.0% in the title leaves the operator nothing to
	// approve; decline in chat instead of writing it to the board.
	if math.Abs(pct) < 0.05 {
		return "", fmt.Errorf("proposed price %.2f equals current %.2f (rounds to +0.0%%); a no-op proposal gives the operator nothing to approve", proposed, previous)
	}
	if targetField == "sale_price" && proposed >= regular {
		return "", fmt.Errorf("sale price %.2f must be below the regular price %.2f", proposed, regular)
	}
	if targetField == "regular_price" && onSale && proposed <= sale {
		return "", fmt.Errorf("regular price %.2f must be above the current sale price %.2f; to change what the product sells for, use target_field: sale_price", proposed, sale)
	}
	if targetField == "regular_price" && hasSale && !onSale && proposed > sale {
		return "", fmt.Errorf("regular price %.2f is above the stored sale price %.2f, so that sale price would take effect", proposed, sale)
	}
	direction := "increase"
	if proposed < previous {
		direction = "decrease"
	}

	currency := cmp.Or(h.Currency, "USD")
	saleSuffix := ""
	if targetField == "sale_price" {
		saleSuffix = " (sale)"
	}
	title := fmt.Sprintf("Price change · %s · %s%.2f → %s%.2f (%+.1f%%)%s",
		productTitleName(p), currencySymbol(currency), previous,
		currencySymbol(currency), proposed, pct, saleSuffix)
	description := fmt.Sprintf(
		"Drafted by Pricing agent (chat) for product #%d. %d benchmarked sources.",
		in.ProductID, len(in.Sources),
	)

	sources := make([]storedSource, 0, len(in.Sources))
	for _, src := range in.Sources {
		comparable := src.Title
		if strings.TrimSpace(comparable) == "" {
			comparable = src.Retailer
		}
		sources = append(sources, storedSource{
			URL:               src.URL,
			Retailer:          src.Retailer,
			ComparableProduct: comparable,
			ObservedPrice:     src.Price,
			Currency:          currency,
		})
	}
	// Same keys as the cadence-mode persona's target, which approve, undo and
	// the board read. "regular_price" holds the value to write, whichever
	// field target_field names.
	target := map[string]any{
		"product_id":             p.ID,
		"product_name":           p.Name,
		"product_sku":            p.SKU,
		"image_url":              p.ImageURL,
		"image_alt":              p.ImageAlt,
		"currency":               currency,
		"previous_price":         previous,
		"proposed_price":         proposed,
		"regular_price":          formatPrice(proposed),
		"target_field":           targetField,
		"regular_price_observed": formatPrice(regular),
		"percent_change":         math.Round(pct*10) / 10,
		"direction":              direction,
		"sources":                sources,
	}
	if hasSale {
		target["sale_price_observed"] = formatPrice(sale)
	}
	dedup := fmt.Sprintf("product:%d", in.ProductID)
	issueID, err := insertOperatorAskedProposal(ctx, h.DB, "pricing", title, description,
		"product_price_change", in.Rationale, target, dedup)
	if err != nil {
		return "", err
	}
	return marshalJSON(produceOutput{
		OK:           true,
		ProposalID:   issueID,
		ProposalType: "product_price_change",
	})
}

// usablePrice parses a store price string. Blank, non-numeric, non-finite,
// zero and negative values are not prices.
func usablePrice(s string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return v, true
}

// formatPrice is the two-decimal string Woo's update path takes.
func formatPrice(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// distinctSources counts the unique retailers in the source set, keyed on
// retailer name (case-insensitive) and falling back to the URL host when a
// label is blank. Two comparables from one retailer collapse to a single
// source — see the cadence-mode persona's identical guard.
func distinctSources(sources []pricingSource) int {
	seen := map[string]struct{}{}
	for _, s := range sources {
		key := strings.ToLower(strings.TrimSpace(s.Retailer))
		if key == "" {
			if u, err := url.Parse(strings.TrimSpace(s.URL)); err == nil && u.Host != "" {
				key = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
			}
		}
		if key == "" {
			continue
		}
		seen[key] = struct{}{}
	}
	return len(seen)
}

// currencySymbol maps an ISO 4217 code to a symbol for the proposal
// title. Unknown codes pass through as-is so a non-supported currency
// still produces a readable title (e.g. "NOK 250.00" instead of breaking).
func currencySymbol(code string) string {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "USD", "":
		return "$"
	case "EUR":
		return "€"
	case "GBP":
		return "£"
	case "JPY":
		return "¥"
	case "CAD":
		return "CA$"
	case "AUD":
		return "A$"
	default:
		return code + " "
	}
}

// Compile-time tool interface assertion.
var _ anthropic.ToolHandler = (*ProduceRecommendationTool)(nil)
