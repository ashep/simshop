package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/ashep/simshop/internal/order"
)

const maxReceiptURLLen = 500

type orderReceiptCreateRequest struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

type orderReceiptResponse struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
}

func toOrderReceiptResponse(rc order.Receipt) orderReceiptResponse {
	return orderReceiptResponse{ID: rc.ID, Kind: rc.Kind, URL: rc.URL, CreatedAt: rc.CreatedAt}
}

// validReceiptURL reports whether s is an absolute http(s) URL with a host
// name. Whitespace anywhere is rejected: url.Parse accepts a space in the
// path, but the email's Markdown link then renders as plain text — and the
// TUI turns a pasted line break into a space.
func validReceiptURL(s string) bool {
	if strings.ContainsFunc(s, unicode.IsSpace) {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// AddOrderReceipt attaches a fiscal receipt link to an order. Authentication
// is enforced by APIKeyMiddleware in front of this handler. The URL is
// trimmed before validation, so the stored value and the duplicate check see
// the same string.
func (h *Handler) AddOrderReceipt(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var req orderReceiptCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, &BadRequestError{Reason: "invalid request body"})
		return
	}
	if req.Kind != order.ReceiptKindSale && req.Kind != order.ReceiptKindRefund {
		h.writeError(w, &BadRequestError{Reason: "invalid kind"})
		return
	}
	link := strings.TrimSpace(req.URL)
	if len(link) > maxReceiptURLLen {
		h.writeError(w, &BadRequestError{Reason: "url too long"})
		return
	}
	if !validReceiptURL(link) {
		h.writeError(w, &BadRequestError{Reason: "invalid url"})
		return
	}

	rc, err := h.orders.AddReceipt(r.Context(), id, req.Kind, link)
	switch {
	case errors.Is(err, order.ErrNotFound):
		h.writeError(w, &NotFoundError{Reason: "order not found"})
		return
	case errors.Is(err, order.ErrReceiptNotAllowed), errors.Is(err, order.ErrReceiptDuplicate):
		h.writeError(w, &ConflictError{Reason: err.Error()})
		return
	case err != nil:
		h.l.Error().Err(err).Str("order_id", id).Str("kind", req.Kind).Msg("add order receipt failed")
		h.writeError(w, err)
		return
	}

	if err := h.resp.Write(w, r, http.StatusCreated, toOrderReceiptResponse(rc)); err != nil {
		h.l.Error().Err(err).Msg("write order receipt response failed")
		h.writeError(w, err)
	}
}
