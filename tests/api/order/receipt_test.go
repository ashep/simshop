//go:build functest

package order_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ashep/simshop/internal/app"
	"github.com/ashep/simshop/tests/pkg/testapp"
)

// postReceipt issues POST /orders/{id}/receipts. Returns (status code, parsed
// JSON body or nil).
func postReceipt(t *testing.T, a *testapp.App, id, apiKey, kind, url string) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"kind": kind, "url": url})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		a.URL("/orders/"+id+"/receipts"), bytes.NewReader(raw))
	require.NoError(t, err)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	rb, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	if len(rb) > 0 && bytes.HasPrefix(bytes.TrimSpace(rb), []byte("{")) {
		_ = json.Unmarshal(rb, &parsed)
	}
	return resp.StatusCode, parsed
}

// listOrderReceipts reads GET /orders and returns the receipts of order id.
func listOrderReceipts(t *testing.T, a *testapp.App, id string) []map[string]any {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, a.URL("/orders"), nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+operatorAPIKey)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var orders []struct {
		ID       string           `json:"id"`
		Receipts []map[string]any `json:"receipts"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&orders))
	for _, o := range orders {
		if o.ID == id {
			return o.Receipts
		}
	}
	t.Fatalf("order %s not in GET /orders", id)
	return nil
}

func TestAddOrderReceipt(main *testing.T) {
	dataDir := makeDataDir(main)
	a := testapp.New(main, dataDir, func(cfg *app.Config) {
		cfg.RateLimit = -1
		cfg.Server.APIKey = operatorAPIKey
	})
	a.Start()
	dsn := a.DSN()

	main.Run("SaleOnPaidOrder", func(t *testing.T) {
		truncateOrders(t, dsn)
		id := seedOrderInStatus(t, dsn, "paid", "en")

		code, body := postReceipt(t, a, id, operatorAPIKey, "sale", "https://r.example/sale-1")
		require.Equal(t, http.StatusCreated, code, body)
		assert.Equal(t, "sale", body["kind"])
		assert.Equal(t, "https://r.example/sale-1", body["url"])
		assert.NotEmpty(t, body["id"])

		got := listOrderReceipts(t, a, id)
		require.Len(t, got, 1)
		assert.Equal(t, "sale", got[0]["kind"])
		assert.Equal(t, "https://r.example/sale-1", got[0]["url"])
	})

	main.Run("RefundOnRefundedOrder", func(t *testing.T) {
		truncateOrders(t, dsn)
		id := seedOrderInStatus(t, dsn, "refunded", "en")

		code, body := postReceipt(t, a, id, operatorAPIKey, "refund", "https://r.example/refund-1")
		require.Equal(t, http.StatusCreated, code, body)
		assert.Equal(t, "refund", body["kind"])
	})

	main.Run("EmptyReceiptsListed", func(t *testing.T) {
		truncateOrders(t, dsn)
		id := seedOrderInStatus(t, dsn, "paid", "en")
		got := listOrderReceipts(t, a, id)
		assert.NotNil(t, got)
		assert.Empty(t, got)
	})

	main.Run("StatusNotAllowed", func(t *testing.T) {
		truncateOrders(t, dsn)
		unpaid := seedOrderInStatus(t, dsn, "awaiting_payment", "en")
		paid := seedOrderInStatus(t, dsn, "paid", "en")

		code, body := postReceipt(t, a, unpaid, operatorAPIKey, "sale", "https://r.example/x")
		assert.Equal(t, http.StatusConflict, code)
		assert.Equal(t, "receipt not allowed in status awaiting_payment", body["error"])

		code, body = postReceipt(t, a, paid, operatorAPIKey, "refund", "https://r.example/y")
		assert.Equal(t, http.StatusConflict, code)
		assert.Equal(t, "receipt not allowed in status paid", body["error"])
		assert.Empty(t, listOrderReceipts(t, a, paid))
	})

	main.Run("UnknownOrder", func(t *testing.T) {
		truncateOrders(t, dsn)
		code, body := postReceipt(t, a, "018f4e3a-0000-7000-8000-00000000dead", operatorAPIKey, "sale",
			"https://r.example/x")
		assert.Equal(t, http.StatusNotFound, code)
		assert.Equal(t, "order not found", body["error"])
	})

	main.Run("NoAPIKey", func(t *testing.T) {
		truncateOrders(t, dsn)
		id := seedOrderInStatus(t, dsn, "paid", "en")
		code, _ := postReceipt(t, a, id, "", "sale", "https://r.example/x")
		assert.Equal(t, http.StatusUnauthorized, code)
	})

	main.Run("BadInput", func(t *testing.T) {
		truncateOrders(t, dsn)
		id := seedOrderInStatus(t, dsn, "paid", "en")

		code, body := postReceipt(t, a, id, operatorAPIKey, "sale", "ftp://r.example/x")
		assert.Equal(t, http.StatusBadRequest, code)
		assert.Equal(t, "invalid url", body["error"])

		code, _ = postReceipt(t, a, id, operatorAPIKey, "gift", "https://r.example/x")
		assert.Equal(t, http.StatusBadRequest, code)
		assert.Empty(t, listOrderReceipts(t, a, id))
	})

	main.Run("DuplicateURL", func(t *testing.T) {
		truncateOrders(t, dsn)
		first := seedOrderInStatus(t, dsn, "paid", "en")
		second := seedOrderInStatus(t, dsn, "paid", "en")

		code, _ := postReceipt(t, a, first, operatorAPIKey, "sale", "https://r.example/dup")
		require.Equal(t, http.StatusCreated, code)

		code, body := postReceipt(t, a, first, operatorAPIKey, "sale", "https://r.example/dup")
		assert.Equal(t, http.StatusConflict, code)
		assert.Equal(t, "receipt already added to order "+first, body["error"])

		// Surrounding whitespace is trimmed before the duplicate check.
		code, body = postReceipt(t, a, second, operatorAPIKey, "sale", "  https://r.example/dup\n")
		assert.Equal(t, http.StatusConflict, code)
		assert.Equal(t, "receipt already added to order "+first, body["error"])

		assert.Len(t, listOrderReceipts(t, a, first), 1)
		assert.Empty(t, listOrderReceipts(t, a, second))
	})
}
