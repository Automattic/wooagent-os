package salessupport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp/mcptest"
)

func TestCooldown_IncludesSkippedWindow(t *testing.T) {
	c := SalesSupport{}.Cooldown()
	if c.TargetKey != "order_id" {
		t.Errorf("TargetKey: got %q want order_id", c.TargetKey)
	}
	if c.Skipped != 30*24*time.Hour {
		t.Errorf("Skipped: got %v want 720h", c.Skipped)
	}
}

func TestCallAbility_LongStoreErrorIsShortened(t *testing.T) {
	c := mcptest.New(t, map[string]mcptest.Ability{
		"wooagent-products/get": func(map[string]any) (any, error) {
			return nil, errors.New(strings.Repeat("x", 1<<20))
		},
	})

	err := callAbility(context.Background(), c, "wooagent-products/get", nil, nil)

	if err == nil || len(err.Error()) >= 1000 {
		t.Errorf("want an error under 1000 characters, got %d", len(fmt.Sprint(err)))
	}
}
