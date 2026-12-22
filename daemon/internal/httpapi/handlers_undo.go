package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/wooagent-os/wooagent-os/daemon/internal/manifest"
	"github.com/wooagent-os/wooagent-os/daemon/internal/mcp"
	"github.com/wooagent-os/wooagent-os/daemon/internal/pep"
	"github.com/wooagent-os/wooagent-os/daemon/internal/telemetry"
)

// undoableProposalTypes enumerates the proposal types Undo can reverse.
// Adding a new type means: (1) the dispatcher must emit a non-empty
// appliedValue in approveOne, and (2) buildUndoParams below must know
// how to derive the reverse-write payload from the original proposal.
var undoableProposalTypes = map[string]struct{}{
	"product_price_change":        {},
	"product_description_rewrite": {},
}

// undoParamsErr lets buildUndoParams return typed failures without
// importing approveError's HTTP semantics.
type undoParamsErr struct {
	HTTPStatus int
	Code       string
	Message    string
}

func (s *Server) handleUndoIssue(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if s.pep == nil {
		writeError(w, http.StatusServiceUnavailable, "mcp_not_configured",
			"daemon started without MCP credentials — set WOOAGENT_MCP_URL/USER/APP_PASSWORD and restart")
		return
	}

	ctx := r.Context()
	var status, proposalType, proposalContent string
	var personaSlug, proposalTarget, batchID, appliedValue, undoneAt sql.NullString
	err := s.store.DB.QueryRowContext(ctx,
		`SELECT status, persona, COALESCE(proposal_type, ''), COALESCE(proposal_content, ''),
		        proposal_target, batch_id, applied_value, undone_at
		 FROM issues WHERE id = ?`, id,
	).Scan(&status, &personaSlug, &proposalType, &proposalContent, &proposalTarget, &batchID, &appliedValue, &undoneAt)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "not_found", "no issue with that id")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if status != "done" {
		writeError(w, http.StatusConflict, "wrong_status",
			"undo requires status=done, found "+status)
		return
	}
	if undoneAt.Valid {
		writeError(w, http.StatusConflict, "already_undone",
			"this issue has already been undone")
		return
	}
	if _, ok := undoableProposalTypes[proposalType]; !ok {
		writeError(w, http.StatusUnprocessableEntity, "not_undoable",
			"proposal_type "+proposalType+" cannot be undone")
		return
	}

	target := map[string]any{}
	if proposalTarget.Valid && proposalTarget.String != "" {
		if err := json.Unmarshal([]byte(proposalTarget.String), &target); err != nil {
			writeError(w, http.StatusInternalServerError, "bad_target", err.Error())
			return
		}
	}

	pid, err := requireIntFromTarget(target, "product_id")
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "bad_proposal_target", err.Error())
		return
	}

	undoField, undoValue, perr := buildUndoParams(proposalType, target)
	if perr != nil {
		writeError(w, perr.HTTPStatus, perr.Code, perr.Message)
		return
	}

	persona := manifest.PersonaMarketing
	if personaSlug.Valid && strings.TrimSpace(personaSlug.String) != "" {
		persona = manifest.Persona(personaSlug.String)
	}
	batchIDStr := ""
	if batchID.Valid {
		batchIDStr = batchID.String
	}

	// 1) Staleness check via wooagent-products/get. Compare the live
	// value of the field we're about to overwrite against
	// issues.applied_value (what we wrote at approve time). If they
	// differ, someone changed it after our approval — bail with a typed
	// 409 so the operator handles it by hand. Pre-migration approvals
	// (applied_value=NULL) skip the check; in practice the UI won't show
	// Undo for those, but the server stays permissive rather than
	// blocking legitimate undo.
	if appliedValue.Valid {
		current, gerr := fetchCurrentFieldValue(ctx, s.pep, persona, pid, undoField, id, batchIDStr)
		if gerr != nil {
			writeError(w, http.StatusBadGateway, "stale_check_failed", gerr.Error())
			return
		}
		if !equalsCanonical(current, appliedValue.String, undoField) {
			// Canonical {"error": {...}} envelope plus a `current` field
			// inside it so the UI's ApiError parser picks up the live
			// value without needing a special-case shape.
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]any{
					"code":    "undo_stale",
					"message": "product was changed after this approval — inspect it in WooCommerce",
					"current": current,
				},
			})
			return
		}
	}

	// 2) Reverse write via PEP — same ability + persona scope as the
	// approve path. The audit row carries issue_id so forensic queries
	// can pair the original approve with its undo.
	params := map[string]any{"id": pid, undoField: undoValue}
	decision, mcpRes, invokeErr := s.pep.Invoke(ctx, pep.Request{
		Persona: persona,
		Ability: "wooagent-products/update",
		Args:    params,
		Intent:  pep.IntentApply,
		Source:  pep.SourceOperator,
		IssueID: id,
		BatchID: batchIDStr,
	})
	if !decision.Allowed {
		if invokeErr != nil {
			if errors.Is(invokeErr, pep.ErrMCPNotConfigured) {
				writeError(w, http.StatusServiceUnavailable, "mcp_not_configured",
					"daemon started without MCP credentials — set WOOAGENT_MCP_URL/USER/APP_PASSWORD and restart")
				return
			}
			writeError(w, http.StatusBadGateway, "mcp_call_failed", invokeErr.Error())
			return
		}
		writePEPDenial(w, decision.Reason)
		return
	}

	// The call going through doesn't mean the store accepted the write.
	if len(mcpRes.Content) == 0 {
		writeError(w, http.StatusBadGateway, "mcp_empty", "MCP returned no content")
		return
	}
	var envelope struct {
		Success bool   `json:"success"`
		Error   string `json:"error,omitempty"`
	}
	if err := json.Unmarshal([]byte(mcpRes.Content[0].Text), &envelope); err != nil {
		writeError(w, http.StatusBadGateway, "mcp_decode", err.Error())
		return
	}
	if !envelope.Success {
		writeError(w, http.StatusBadGateway, "ability_failed", mcp.Excerpt(envelope.Error))
		return
	}

	// 3) Stamp undone_at idempotently. status stays 'done' — the
	// operator's verdict (approve) wasn't retracted; they're saying
	// "and also, please put it back."
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.store.DB.ExecContext(ctx,
		`UPDATE issues SET undone_at = ?, updated_at = ? WHERE id = ? AND undone_at IS NULL`,
		now, now, id,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n != 1 {
		writeError(w, http.StatusConflict, "already_undone",
			"this issue was undone concurrently")
		return
	}

	_ = telemetry.RecordVerdict(ctx, s.store.DB, id, telemetry.Verdict{
		Kind:      telemetry.VerdictUndo,
		DecidedAt: time.Now().UTC(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"id":         id,
		"status":     "done",
		"undone_at":  now,
		"ability":    "wooagent-products/update",
		"audit_id":   decision.AuditID,
		"updated_at": now,
	})
}

// buildUndoParams derives the (field, value) pair we need to write to
// reverse an approve. For price changes, the field comes from
// target.target_field (defaulting to regular_price for back-compat with
// proposals that predate the sale-price work) and the value is the
// formatted previous_price, or blank to remove a sale price that wasn't
// there before. For description rewrites, the field is
// "description" and the value is target.previous (the body the product
// had before we shipped the rewrite).
func buildUndoParams(proposalType string, target map[string]any) (field string, value string, err *undoParamsErr) {
	switch proposalType {
	case "product_price_change":
		field = "regular_price"
		if v, ok := target["target_field"].(string); ok {
			v = strings.TrimSpace(v)
			switch v {
			case "regular_price", "sale_price":
				field = v
			case "":
				// fall through: default already set
			default:
				return "", "", &undoParamsErr{
					HTTPStatus: http.StatusUnprocessableEntity,
					Code:       "bad_proposal_target",
					Message:    "invalid target_field " + v,
				}
			}
		}
		prev, present := target["previous_price"]
		if !present {
			return "", "", &undoParamsErr{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       "no_prior_value",
				Message:    "proposal target has no previous_price; cannot undo",
			}
		}
		var f float64
		switch n := prev.(type) {
		case float64:
			f = n
		case string:
			parsed, perr := strconv.ParseFloat(strings.TrimSpace(n), 64)
			if perr != nil {
				return "", "", &undoParamsErr{HTTPStatus: http.StatusUnprocessableEntity, Code: "no_prior_value", Message: "previous_price is not numeric"}
			}
			f = parsed
		default:
			return "", "", &undoParamsErr{HTTPStatus: http.StatusUnprocessableEntity, Code: "no_prior_value", Message: fmt.Sprintf("previous_price has unexpected type %T", prev)}
		}
		if f <= 0 {
			return "", "", &undoParamsErr{HTTPStatus: http.StatusUnprocessableEntity, Code: "no_prior_value", Message: "previous_price must be > 0"}
		}
		if field == "sale_price" && hadNoSale(target) {
			return field, "", nil
		}
		value = strconv.FormatFloat(f, 'f', 2, 64)
		return field, value, nil

	case "product_description_rewrite":
		prev, _ := target["previous"].(string)
		if strings.TrimSpace(prev) == "" {
			return "", "", &undoParamsErr{
				HTTPStatus: http.StatusUnprocessableEntity,
				Code:       "no_prior_value",
				Message:    "proposal target has no previous description; cannot undo",
			}
		}
		return "description", prev, nil

	default:
		return "", "", &undoParamsErr{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       "not_undoable",
			Message:    "proposal_type " + proposalType + " cannot be undone",
		}
	}
}

// hadNoSale reports whether the store showed no sale price in effect when
// the proposal was made, in which case undoing a sale means removing it.
// WooCommerce applies a sale price only when it is below the regular price.
// It is false when the proposal doesn't record the regular price.
func hadNoSale(target map[string]any) bool {
	regular, ok := observedPrice(target, "regular_price_observed")
	if !ok {
		return false
	}
	sale, ok := observedPrice(target, "sale_price_observed")
	return !ok || sale >= regular
}

// observedPrice reads a price string recorded on the proposal target. Only
// a finite value above zero is a price.
func observedPrice(target map[string]any, key string) (float64, bool) {
	s, _ := target[key].(string)
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return v, true
}

// fetchCurrentFieldValue calls wooagent-products/get via PEP and returns
// the named field's current value as a string. Used by the staleness
// check.
func fetchCurrentFieldValue(
	ctx context.Context,
	p *pep.PEP,
	persona manifest.Persona,
	productID int,
	field, issueID, batchID string,
) (string, error) {
	decision, mcpRes, err := p.Invoke(ctx, pep.Request{
		Persona: persona,
		Ability: "wooagent-products/get",
		Args:    map[string]any{"id": productID},
		Intent:  pep.IntentRead,
		Source:  pep.SourceOperator,
		IssueID: issueID,
		BatchID: batchID,
	})
	if err != nil {
		return "", err
	}
	if !decision.Allowed {
		return "", fmt.Errorf("PEP denied wooagent-products/get: %s", decision.Reason)
	}
	if len(mcpRes.Content) == 0 {
		return "", fmt.Errorf("wooagent-products/get returned empty content")
	}
	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error,omitempty"`
	}
	if err := json.Unmarshal([]byte(mcpRes.Content[0].Text), &env); err != nil {
		return "", fmt.Errorf("decode envelope: %w", err)
	}
	if !env.Success {
		return "", fmt.Errorf("wooagent-products/get not successful: %s", mcp.Excerpt(env.Error))
	}
	var data map[string]any
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return "", fmt.Errorf("decode data: %w", err)
	}
	switch v := data[field].(type) {
	case string:
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', 2, 64), nil
	case nil:
		return "", nil
	default:
		return fmt.Sprintf("%v", v), nil
	}
}

// equalsCanonical compares a live field value to our recorded applied
// value, tolerating Woo's whitespace and decimal-formatting quirks for
// price fields (where "44.99" and "44.9900" and " 44.99 " all mean the
// same thing). For description fields it's a byte-for-byte compare
// after TrimSpace on both sides — Woo doesn't re-format descriptions.
func equalsCanonical(live, applied, field string) bool {
	switch field {
	case "regular_price", "sale_price":
		l, lerr := strconv.ParseFloat(strings.TrimSpace(live), 64)
		a, aerr := strconv.ParseFloat(strings.TrimSpace(applied), 64)
		if lerr != nil || aerr != nil {
			return strings.TrimSpace(live) == strings.TrimSpace(applied)
		}
		return strconv.FormatFloat(l, 'f', 2, 64) == strconv.FormatFloat(a, 'f', 2, 64)
	default:
		return strings.TrimSpace(live) == strings.TrimSpace(applied)
	}
}
