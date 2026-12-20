package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// OrderAttr is a rendered order attribute (title/value in the order's language).
type OrderAttr struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Price int    `json:"price"`
}

// OrderHistoryEntry is one order status-history row.
type OrderHistoryEntry struct {
	Status    string  `json:"status"`
	Note      *string `json:"note"`
	CreatedAt string  `json:"created_at"`
}

// OrderInvoice is one provider invoice attached to an order.
type OrderInvoice struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	PageURL  string `json:"page_url"`
	Amount   int    `json:"amount"`
	Currency string `json:"currency"`
}

// OrderReceipt is one fiscal receipt link attached to an order.
type OrderReceipt struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_at"`
}

// OrderItem mirrors the API OrderItem schema: Price is the unit price before
// discount, Discount the line's promo discount.
type OrderItem struct {
	ProductID string      `json:"product_id"`
	Qty       int         `json:"qty"`
	Price     int         `json:"price"`
	Discount  int         `json:"discount"`
	Attrs     []OrderAttr `json:"attrs"`
}

// Products renders the order's items as "id", "id ×2", joined by ", ".
func (o *Order) Products() string {
	parts := make([]string, len(o.Items))
	for i, it := range o.Items {
		parts[i] = it.Label()
	}
	return strings.Join(parts, ", ")
}

// Label renders the item as its product id, with "×qty" when qty > 1.
func (it OrderItem) Label() string {
	if it.Qty > 1 {
		return fmt.Sprintf("%s ×%d", it.ProductID, it.Qty)
	}
	return it.ProductID
}

// Order mirrors the API OrderRecord schema (read side).
type Order struct {
	ID              string              `json:"id"`
	Status          string              `json:"status"`
	Email           string              `json:"email"`
	Price           int                 `json:"price"`
	Currency        string              `json:"currency"`
	Lang            string              `json:"lang"`
	FirstName       string              `json:"first_name"`
	MiddleName      *string             `json:"middle_name"`
	LastName        string              `json:"last_name"`
	Country         string              `json:"country"`
	City            string              `json:"city"`
	Phone           string              `json:"phone"`
	Address         string              `json:"address"`
	AdminNote       *string             `json:"admin_note"`
	CustomerNote    *string             `json:"customer_note"`
	TrackingNumber  *string             `json:"tracking_number"`
	PromoCode       *string             `json:"promo_code"`
	DiscountPercent *int                `json:"discount_percent"`
	Discount        *int                `json:"discount"`
	CreatedAt       string              `json:"created_at"`
	UpdatedAt       string              `json:"updated_at"`
	Items           []OrderItem         `json:"items"`
	History         []OrderHistoryEntry `json:"history"`
	Invoices        []OrderInvoice      `json:"invoices"`
	Receipts        []OrderReceipt      `json:"receipts"`
}

// Client is a thin Bearer-authenticated HTTP client for the simshop API.
type Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

// NewClient builds a client for baseURL authenticated with apiKey.
func NewClient(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		http:    http.DefaultClient,
	}
}

// ListOrders returns all orders, optionally filtered by status.
func (c *Client) ListOrders(ctx context.Context, statuses []string) ([]Order, error) {
	u := c.baseURL + "/orders"
	if len(statuses) > 0 {
		q := url.Values{}
		q.Set("status", strings.Join(statuses, ","))
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request orders: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return nil, apiError(resp)
	}
	var orders []Order
	if err := json.NewDecoder(resp.Body).Decode(&orders); err != nil {
		return nil, fmt.Errorf("decode orders: %w", err)
	}
	return orders, nil
}

// GetOrder returns a single order by id (filters the list; no single-record endpoint
// exists). The id may be a full UUID or any unique short prefix.
func (c *Client) GetOrder(ctx context.Context, id string) (*Order, error) {
	orders, err := c.ListOrders(ctx, nil)
	if err != nil {
		return nil, err
	}
	return matchOrder(orders, id)
}

// SetStatus updates an order's status and returns the resulting status.
func (c *Client) SetStatus(ctx context.Context, id, status, tracking, note string) (string, error) {
	payload := map[string]string{"status": status}
	if tracking != "" {
		payload["tracking_number"] = tracking
	}
	if note != "" {
		payload["note"] = note
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.baseURL+"/orders/"+id+"/status", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request status update: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return "", apiError(resp)
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	return out.Status, nil
}

// AddReceipt attaches a receipt of kind ("sale" or "refund") with url to an
// order. The server decides whether the order's status allows the kind and
// rejects a URL already attached to any order.
func (c *Client) AddReceipt(ctx context.Context, id, kind, url string) (*OrderReceipt, error) {
	b, err := json.Marshal(map[string]string{"kind": kind, "url": url})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/orders/"+id+"/receipts", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request add receipt: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return nil, apiError(resp)
	}
	var rc OrderReceipt
	if err := json.NewDecoder(resp.Body).Decode(&rc); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &rc, nil
}

// StatsDay is the visit count for one calendar day.
type StatsDay struct {
	Date   string `json:"date"`
	Visits int    `json:"visits"`
}

// StatsProduct is one entry of the most-viewed products list; Title may be empty.
type StatsProduct struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Views int    `json:"views"`
}

// Stats mirrors the GET /stats response.
type Stats struct {
	Days        []StatsDay     `json:"days"`
	TopProducts []StatsProduct `json:"top_products"`
}

// ErrStatsNotConfigured is returned by GetStats when the server answers 404.
var ErrStatsNotConfigured = errors.New("stats are not configured on the server")

// GetStats returns visit statistics for the last days days.
func (c *Client) GetStats(ctx context.Context, days int) (*Stats, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/stats?days="+strconv.Itoa(days), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request stats: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrStatsNotConfigured
	}
	if resp.StatusCode/100 != 2 {
		return nil, apiError(resp)
	}
	var st Stats
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return nil, fmt.Errorf("decode stats: %w", err)
	}
	return &st, nil
}

// apiError turns a non-2xx response into an error using the {"error": ...} body when present.
func apiError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var er struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &er) == nil && er.Error != "" {
		return fmt.Errorf("%s (HTTP %d)", er.Error, resp.StatusCode)
	}
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}
