// Package salessupport — see sales_support.go for the persona overview.
//
// This file holds the prompt-construction redaction layer. The persona
// reads orders that carry customer PII (name + email), and
// redactOrderForPrompt is the single point at which that PII is dropped
// before an order reaches the LLM provider the operator has configured.
// The redaction itself lives in orderctx, shared with the chat order
// tools.
package salessupport

import "github.com/wooagent-os/wooagent-os/daemon/internal/orderctx"

// promptContext is the redacted subset of an order that draftMessage
// passes to the LLM. Adding a PII field to it breaks the redaction
// guarantee and the rule-lock test (sales_support_redaction_test.go)
// will fail.
type promptContext = orderctx.PromptOrder

// redactOrderForPrompt builds a promptContext from a full order. It
// does not mutate o. The returned struct is the only data shape that
// crosses the prompt boundary on its way to the LLM provider.
func redactOrderForPrompt(o order) promptContext {
	return orderctx.Redact(o)
}
