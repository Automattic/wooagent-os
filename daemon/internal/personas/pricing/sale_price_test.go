package pricing

import (
	"strings"
	"testing"

	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp/mcptest"
	"github.com/wooagent-os/wooagent-os/daemon/internal/personas"
)

// pricedRecord is a fake store record for a simple product.
func pricedRecord(id int, regular, sale string) map[string]any {
	return map[string]any{"id": id, "name": "Mug", "type": "simple", "regular_price": regular, "sale_price": sale}
}

func oneProduct(regular, sale string) map[string]mcptest.Ability {
	return map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) { return pricedRecord(1, regular, sale), nil },
	}
}

// parentStore is a variable or grouped parent over the given children, each a
// {regular, sale} pair numbered from 11.
func parentStore(kind string, prices ...[2]string) map[string]mcptest.Ability {
	ids := []int{}
	children := []map[string]any{}
	for i, p := range prices {
		ids = append(ids, 11+i)
		children = append(children, pricedRecord(11+i, p[0], p[1]))
	}
	return map[string]mcptest.Ability{
		"wooagent-products/get": func(params map[string]any) (any, error) {
			id := int(params["id"].(float64))
			if id == 1 {
				return map[string]any{"id": 1, "name": "Set", "type": kind, "grouped_products": ids}, nil
			}
			return children[id-11], nil
		},
		"wooagent-products/variations-list": func(map[string]any) (any, error) {
			return map[string]any{"parent_id": 1, "variations": children}, nil
		},
	}
}

func assertSkipped(t *testing.T, got personas.Drafted, err error, reasonParts ...string) {
	t.Helper()
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if !got.Skipped {
		t.Fatalf("want a skip, got %q", got.Title)
	}
	for _, part := range reasonParts {
		if !strings.Contains(got.SkipReason, part) {
			t.Errorf("reason %q is missing %q", got.SkipReason, part)
		}
	}
}

func TestDraftForProduct_SaleNotBelowRegularIsSkipped(t *testing.T) {
	for name, proposed := range map[string]float64{"above": 110, "rounds up to equal": 99.999} {
		t.Run(name, func(t *testing.T) {
			fakeBenchmark(t, proposed, 0, 90)
			got, err := draftFromStore(t, oneProduct("100.00", "90.00"), 1)
			want := "110.00"
			if proposed < 100 {
				want = "100.00"
			}
			assertSkipped(t, got, err, "sale price "+want, "regular price 100.00")
		})
	}
}

func TestDraftForProduct_SaleBelowRegularIsProposed(t *testing.T) {
	fakeBenchmark(t, 72, 0, 80)
	got, err := draftFromStore(t, oneProduct("100.00", "80.00"), 1)
	if err != nil || got.Skipped {
		t.Fatalf("draft: err=%v skipped=%v reason=%q", err, got.Skipped, got.SkipReason)
	}
	assertNumber(t, got.Target, "previous_price", 80)
	assertNumber(t, got.Target, "percent_change", -10)
}

func TestDraftForProduct_ProposedPriceIsRoundedToCents(t *testing.T) {
	fakeBenchmark(t, 89.996, 0, 100)
	got, err := draftFromStore(t, oneProduct("100.00", ""), 1)
	if err != nil || got.Skipped {
		t.Fatalf("draft: err=%v skipped=%v reason=%q", err, got.Skipped, got.SkipReason)
	}
	assertNumber(t, got.Target, "proposed_price", 90)
	assertNumber(t, got.Target, "percent_change", -10)
}

// The median anchor is 90 and the benchmark says 99, so every child moves up
// 10%. The third child's sale would reach its regular price.
func TestDraftForProduct_ChildWithSaleNotBelowRegularIsLeftOut(t *testing.T) {
	for _, kind := range []string{"variable", "grouped"} {
		t.Run(kind, func(t *testing.T) {
			fakeBenchmark(t, 99, 0, 90)
			got, err := draftFromStore(t, parentStore(kind,
				[2]string{"80.00", ""}, [2]string{"100.00", "90.00"}, [2]string{"95.00", "90.00"}), 1)
			if err != nil || got.Skipped {
				t.Fatalf("draft: err=%v skipped=%v reason=%q", err, got.Skipped, got.SkipReason)
			}
			children := append([]personas.Drafted{got}, got.BatchSiblings...)
			if len(children) != 2 {
				t.Fatalf("children = %d, want 2", len(children))
			}
			for i, id := range []int{11, 12} {
				if children[i].Target["product_id"] != id {
					t.Errorf("child %d product_id = %v, want %d", i, children[i].Target["product_id"], id)
				}
			}
		})
	}
}

func TestDraftForProduct_AllChildrenLeftOut(t *testing.T) {
	for _, kind := range []string{"variable", "grouped"} {
		t.Run(kind, func(t *testing.T) {
			fakeBenchmark(t, 99, 0, 90)
			got, err := draftFromStore(t, parentStore(kind,
				[2]string{"95.00", "90.00"}, [2]string{"92.00", "90.00"}), 1)
			assertSkipped(t, got, err, "none could be proposed", "sale price at or above its regular price")
		})
	}
}

func TestPickAnchors_NonFinitePricesAreNoPrice(t *testing.T) {
	for _, bad := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		t.Run(bad, func(t *testing.T) {
			if v, field, ok := pickAnchorPrice(product{RegularPrice: bad}); ok {
				t.Errorf("product regular %q: got %v %q", bad, v, field)
			}
			if v, field, ok := pickAnchorPrice(product{RegularPrice: "10", SalePrice: bad}); !ok || v != 10 || field != "regular_price" {
				t.Errorf("product sale %q: got %v %q %v", bad, v, field, ok)
			}
			if v, field, ok := pickVariationAnchor(variation{RegularPrice: bad}); ok {
				t.Errorf("variation regular %q: got %v %q", bad, v, field)
			}
			if v, field, ok := pickVariationAnchor(variation{RegularPrice: "10", SalePrice: bad}); !ok || v != 10 || field != "regular_price" {
				t.Errorf("variation sale %q: got %v %q %v", bad, v, field, ok)
			}
		})
	}
}
