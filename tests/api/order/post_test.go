//go:build functest

package order_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ashep/simshop/internal/app"
	"github.com/ashep/simshop/tests/pkg/testapp"
)

const testProductYAML = `
name:
  en: Widget
  uk: Віджет
description:
  en: A test product
  uk: Тестовий продукт
prices:
  default:
    currency: USD
    value: 49.99
attrs:
  display_color:
    en:
      title: Display color
      values:
        red:
          title: Red
    uk:
      title: Колір дисплея
      values:
        red:
          title: Червоний
attr_prices:
  display_color:
    red:
      default: 10.00
promo_codes:
  SAVE15: 15
`

const testShopYAML = `
shop:
  countries:
    ua:
      name:
        en: Ukraine
      currency:
        en: UAH
      phone_code: "+380"
    us:
      name:
        en: United States
      currency:
        en: USD
      phone_code: "+1"
`

func encodePubPEM(pub *ecdsa.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

var testECDSAKey *ecdsa.PrivateKey

func init() {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	testECDSAKey = k
}

func pubKeyPayload(t *testing.T) []byte {
	t.Helper()
	pemBytes, err := encodePubPEM(&testECDSAKey.PublicKey)
	require.NoError(t, err)
	return []byte(`{"key":"` + base64.StdEncoding.EncodeToString(pemBytes) + `"}`)
}

func signWebhookBody(t *testing.T, body []byte) string {
	t.Helper()
	h := sha256.Sum256(body)
	sig, err := ecdsa.SignASN1(rand.Reader, testECDSAKey, h[:])
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(sig)
}

func makeDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "shop.yaml"), []byte(testShopYAML), 0644))
	productDir := filepath.Join(dir, "products", "widget")
	require.NoError(t, os.MkdirAll(productDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(productDir, "product.yaml"), []byte(testProductYAML), 0644))
	return dir
}

// truncateOrders wipes orders, invoice_history, and order_history so each
// subtest starts clean.
func truncateOrders(t *testing.T, dsn string) {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	require.NoError(t, err)
	defer pool.Close()
	_, err = pool.Exec(t.Context(),
		"TRUNCATE invoice_history, order_receipts, order_attrs, order_invoices, order_history, orders RESTART IDENTITY CASCADE")
	require.NoError(t, err)
}

type orderRow struct {
	ID              string
	Status          string
	Email           string
	Price           int
	Currency        string
	Lang            string
	FirstName       string
	MiddleName      *string
	LastName        string
	Country         string
	City            string
	Phone           string
	Address         string
	CustomerNote    *string
	PromoCode       *string
	DiscountPercent *int
	Discount        *int
	GAClientID      *string
	GASessionID     *string
	MetaFBP         *string
	MetaFBC         *string
	ClientIP        *string
	UserAgent       *string
}

type orderItemRow struct {
	ID        string
	Position  int
	ProductID string
	Qty       int
	Price     int
	Discount  int
}

type orderAttrRow struct {
	OrderID   string
	ItemID    string
	AttrName  string
	AttrValue string
	AttrPrice int
}

type orderHistoryRow struct {
	OrderID string
	Status  string
	Note    *string
}

func fetchOrders(t *testing.T, dsn string) []orderRow {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	require.NoError(t, err)
	defer pool.Close()

	rows, err := pool.Query(t.Context(), `
		SELECT id::text, status::text, email, price, currency, lang,
		       first_name, middle_name, last_name,
		       country, city, phone, address,
		       customer_note,
		       promo_code, discount_percent, discount,
		       ga_client_id, ga_session_id,
		       meta_fbp, meta_fbc, client_ip, user_agent
		FROM orders
		ORDER BY created_at`)
	require.NoError(t, err)
	defer rows.Close()

	var out []orderRow
	for rows.Next() {
		var r orderRow
		require.NoError(t, rows.Scan(
			&r.ID, &r.Status, &r.Email, &r.Price, &r.Currency, &r.Lang,
			&r.FirstName, &r.MiddleName, &r.LastName,
			&r.Country, &r.City, &r.Phone, &r.Address,
			&r.CustomerNote,
			&r.PromoCode, &r.DiscountPercent, &r.Discount,
			&r.GAClientID, &r.GASessionID,
			&r.MetaFBP, &r.MetaFBC, &r.ClientIP, &r.UserAgent,
		))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func fetchOrderItems(t *testing.T, dsn, orderID string) []orderItemRow {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	require.NoError(t, err)
	defer pool.Close()

	rows, err := pool.Query(t.Context(), `
		SELECT id::text, position, product_id, qty, price, discount
		FROM order_items
		WHERE order_id = $1::uuid
		ORDER BY position`, orderID)
	require.NoError(t, err)
	defer rows.Close()

	var out []orderItemRow
	for rows.Next() {
		var r orderItemRow
		require.NoError(t, rows.Scan(&r.ID, &r.Position, &r.ProductID, &r.Qty, &r.Price, &r.Discount))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func fetchOrderAttrs(t *testing.T, dsn, orderID string) []orderAttrRow {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	require.NoError(t, err)
	defer pool.Close()

	rows, err := pool.Query(t.Context(), `
		SELECT order_id::text, item_id::text, attr_name, attr_value, attr_price
		FROM order_attrs
		WHERE order_id = $1::uuid
		ORDER BY attr_name`, orderID)
	require.NoError(t, err)
	defer rows.Close()

	var out []orderAttrRow
	for rows.Next() {
		var r orderAttrRow
		require.NoError(t, rows.Scan(&r.OrderID, &r.ItemID, &r.AttrName, &r.AttrValue, &r.AttrPrice))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func fetchOrderHistory(t *testing.T, dsn, orderID string) []orderHistoryRow {
	t.Helper()
	pool, err := pgxpool.New(t.Context(), dsn)
	require.NoError(t, err)
	defer pool.Close()

	rows, err := pool.Query(t.Context(), `
		SELECT order_id::text, status::text, note
		FROM order_history
		WHERE order_id = $1::uuid
		ORDER BY created_at`, orderID)
	require.NoError(t, err)
	defer rows.Close()

	var out []orderHistoryRow
	for rows.Next() {
		var r orderHistoryRow
		require.NoError(t, rows.Scan(&r.OrderID, &r.Status, &r.Note))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestCreateOrder(main *testing.T) {
	dataDir := makeDataDir(main)

	pubPayload := pubKeyPayload(main)

	mbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/merchant/pubkey" {
			_, _ = w.Write(pubPayload)
			return
		}
		// order_invoices' PK is the invoice id, so subtests creating several orders need a
		// distinct one per call: derive it from the order id the handler sends as reference.
		var req struct {
			MerchantPaymInfo struct {
				Reference string `json:"reference"`
			} `json:"merchantPaymInfo"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"invoiceId":"inv-%s","pageUrl":"https://pay.example/inv-existing"}`,
			req.MerchantPaymInfo.Reference)
	}))
	main.Cleanup(mbServer.Close)

	a := testapp.New(main, dataDir, func(cfg *app.Config) {
		cfg.Monobank.ServiceURL = mbServer.URL
		cfg.RateLimit = -1 // disable rate limiting so subtests don't hit 429
	})
	a.Start()

	validBody := func(overrides map[string]any) []byte {
		payload := map[string]any{
			"items":      []map[string]any{{"product_id": "widget", "qty": 1}},
			"lang":       "en",
			"first_name": "Іван",
			"last_name":  "Іваненко",
			"phone":      "+380501234567",
			"email":      "ivan@example.com",
			"country":    "ua",
			"city":       "Київ",
			"address":    "Відділення №5",
		}
		for k, v := range overrides {
			if v == nil {
				delete(payload, k)
			} else {
				payload[k] = v
			}
		}
		b, _ := json.Marshal(payload)
		return b
	}

	do := func(t *testing.T, body []byte) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.URL("/orders"), bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	main.Run("Returns201AndPersistsRow", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(nil))
		assert.Equal(t, http.StatusCreated, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"payment_url": "https://pay.example/inv-existing"}`, string(body))

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		r := rows[0]
		items := fetchOrderItems(t, a.DSN(), r.ID)
		require.Len(t, items, 1)
		assert.Equal(t, "widget", items[0].ProductID)
		assert.Equal(t, 1, items[0].Qty)
		assert.Equal(t, 4999, items[0].Price)
		assert.Equal(t, 0, items[0].Discount)
		assert.Equal(t, "awaiting_payment", r.Status)
		assert.Equal(t, "ivan@example.com", r.Email)
		assert.Equal(t, 4999, r.Price)
		assert.Equal(t, "USD", r.Currency)
		assert.Equal(t, "en", r.Lang)
		assert.Equal(t, "Іван", r.FirstName)
		assert.Nil(t, r.MiddleName)
		assert.Equal(t, "Іваненко", r.LastName)
		assert.Equal(t, "ua", r.Country)
		assert.Equal(t, "Київ", r.City)
		assert.Equal(t, "+380501234567", r.Phone)
		assert.Equal(t, "Відділення №5", r.Address)
		assert.Nil(t, r.CustomerNote)
		assert.Nil(t, r.PromoCode)
		assert.Nil(t, r.DiscountPercent)
		assert.Nil(t, r.Discount)

		assert.Empty(t, fetchOrderAttrs(t, a.DSN(), r.ID))

		history := fetchOrderHistory(t, a.DSN(), r.ID)
		require.Len(t, history, 2)
		assert.Equal(t, r.ID, history[0].OrderID)
		assert.Equal(t, "new", history[0].Status)
		assert.Nil(t, history[0].Note)
		assert.Equal(t, r.ID, history[1].OrderID)
		assert.Equal(t, "awaiting_payment", history[1].Status)
		assert.Nil(t, history[1].Note)
	})

	main.Run("WithAttributesCalculatesAddOnPriceAndPersistsAttrRow", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{
			"items": []map[string]any{{
				"product_id": "widget", "qty": 1, "attributes": map[string]string{"display_color": "red"},
			}},
		}))
		assert.Equal(t, http.StatusCreated, resp.StatusCode)

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		r := rows[0]
		assert.Equal(t, 5999, r.Price) // 49.99 + 10.00 → 5999 cents

		attrs := fetchOrderAttrs(t, a.DSN(), r.ID)
		require.Len(t, attrs, 1)
		assert.Equal(t, "Display color", attrs[0].AttrName)
		assert.Equal(t, "Red", attrs[0].AttrValue)
		assert.Equal(t, 1000, attrs[0].AttrPrice) // 10.00 → 1000 cents
	})

	main.Run("CartPersistsItemsInOrderWithTheirAttrs", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{
			"items": []map[string]any{
				{"product_id": "widget", "qty": 2, "attributes": map[string]string{"display_color": "red"}},
				{"product_id": "widget", "qty": 1},
			},
		}))
		assert.Equal(t, http.StatusCreated, resp.StatusCode)

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		assert.Equal(t, 5999*2+4999, rows[0].Price)

		items := fetchOrderItems(t, a.DSN(), rows[0].ID)
		require.Len(t, items, 2)
		assert.Equal(t, orderItemRow{ID: items[0].ID, Position: 0, ProductID: "widget", Qty: 2, Price: 5999}, items[0])
		assert.Equal(t, orderItemRow{ID: items[1].ID, Position: 1, ProductID: "widget", Qty: 1, Price: 4999}, items[1])

		attrs := fetchOrderAttrs(t, a.DSN(), rows[0].ID)
		require.Len(t, attrs, 1)
		assert.Equal(t, items[0].ID, attrs[0].ItemID)
	})

	main.Run("WithPromoCodePersistsDiscount", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"promo_code": "save15"}))
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		r := rows[0]
		assert.Equal(t, 4200, r.Price)
		require.NotNil(t, r.PromoCode)
		assert.Equal(t, "SAVE15", *r.PromoCode)
		require.NotNil(t, r.DiscountPercent)
		assert.Equal(t, 15, *r.DiscountPercent)
		require.NotNil(t, r.Discount)
		assert.Equal(t, 799, *r.Discount)
	})

	main.Run("InvalidPromoCodeReturns400AndDoesNotInsert", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"promo_code": "BOGUS"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"error": "invalid promo code"}`, string(body))
		assert.Empty(t, fetchOrders(t, a.DSN()))
	})

	main.Run("PromoCodeUsedTwiceBySamePhoneReturns400", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"promo_code": "SAVE15"}))
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		// Different code case and phone formatting still match.
		resp = do(t, validBody(map[string]any{"promo_code": "save15", "phone": "+38 (050) 123-45-67"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.JSONEq(t, `{"error": "promo code already used"}`, string(body))
		assert.Len(t, fetchOrders(t, a.DSN()), 1)

		// Ordering without the code is still allowed.
		resp = do(t, validBody(nil))
		assert.Equal(t, http.StatusCreated, resp.StatusCode)
	})

	main.Run("PromoCodeUsedByAnotherPhoneIsAccepted", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"promo_code": "SAVE15"}))
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		resp = do(t, validBody(map[string]any{"promo_code": "SAVE15", "phone": "+380509999999"}))
		assert.Equal(t, http.StatusCreated, resp.StatusCode)
		assert.Len(t, fetchOrders(t, a.DSN()), 2)
	})

	main.Run("PromoCodeFromCancelledOrderCanBeReused", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"promo_code": "SAVE15"}))
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		pool, err := pgxpool.New(t.Context(), a.DSN())
		require.NoError(t, err)
		_, err = pool.Exec(t.Context(), `UPDATE orders SET status = 'cancelled'`)
		pool.Close()
		require.NoError(t, err)

		resp = do(t, validBody(map[string]any{"promo_code": "SAVE15"}))
		assert.Equal(t, http.StatusCreated, resp.StatusCode)
	})

	main.Run("PersistsAnalyticsIDs", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{
			"ga_client_id":  "1234567890.1761400000",
			"ga_session_id": "1761400000",
		}))
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].GAClientID)
		assert.Equal(t, "1234567890.1761400000", *rows[0].GAClientID)
		require.NotNil(t, rows[0].GASessionID)
		assert.Equal(t, "1761400000", *rows[0].GASessionID)
	})

	main.Run("WithoutAnalyticsIDsStoresNull", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(nil))
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		assert.Nil(t, rows[0].GAClientID)
		assert.Nil(t, rows[0].GASessionID)
	})

	main.Run("MalformedAnalyticsIDReturns400", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"ga_client_id": "<script>"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		resp = do(t, validBody(map[string]any{"ga_session_id": "abc"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Empty(t, fetchOrders(t, a.DSN()))
	})

	main.Run("PersistsMetaMatchingData", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		body := validBody(map[string]any{
			"meta_fbp": "fb.1.1761400000000.123456789",
			"meta_fbc": "fb.1.1761400000000.IwAR0abc-_1",
		})
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.URL("/orders"), bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Mozilla/5.0 (iPhone)")
		req.Header.Set("CF-Connecting-IP", "203.0.113.7")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		rows := fetchOrders(t, a.DSN())
		require.Len(t, rows, 1)
		r := rows[0]
		require.NotNil(t, r.MetaFBP)
		assert.Equal(t, "fb.1.1761400000000.123456789", *r.MetaFBP)
		require.NotNil(t, r.MetaFBC)
		assert.Equal(t, "fb.1.1761400000000.IwAR0abc-_1", *r.MetaFBC)
		require.NotNil(t, r.ClientIP)
		assert.Equal(t, "203.0.113.7", *r.ClientIP)
		require.NotNil(t, r.UserAgent)
		assert.Equal(t, "Mozilla/5.0 (iPhone)", *r.UserAgent)
	})

	main.Run("MalformedMetaCookieReturns400", func(t *testing.T) {
		truncateOrders(t, a.DSN())

		resp := do(t, validBody(map[string]any{"meta_fbp": "<script>"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		resp = do(t, validBody(map[string]any{"meta_fbc": "fb.1.2.has spaces"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Empty(t, fetchOrders(t, a.DSN()))
	})

	main.Run("MissingProductIDReturns400AndDoesNotInsert", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		resp := do(t, validBody(map[string]any{"items": nil}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		assert.Empty(t, fetchOrders(t, a.DSN()))
	})

	main.Run("MissingEmailReturns400", func(t *testing.T) {
		resp := do(t, validBody(map[string]any{"email": nil}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	main.Run("MissingCountryReturns400", func(t *testing.T) {
		resp := do(t, validBody(map[string]any{"country": nil}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})

	main.Run("UnknownProductReturns404", func(t *testing.T) {
		resp := do(t, validBody(map[string]any{"items": []map[string]any{{"product_id": "no-such-product", "qty": 1}}}))
		assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	})

	main.Run("CountryNotInAllowedListReturns400AndDoesNotInsert", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		// "fr" is not in shop.yaml's countries (ua, us)
		resp := do(t, validBody(map[string]any{"country": "fr"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Contains(t, string(body), "invalid country")
		assert.Empty(t, fetchOrders(t, a.DSN()))
	})

	main.Run("UnknownLangReturns400", func(t *testing.T) {
		resp := do(t, validBody(map[string]any{"lang": "fr"}))
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

func TestCreateOrder_Monobank(main *testing.T) {
	dataDir := makeDataDir(main)

	pubPayload2 := pubKeyPayload(main)

	// Monobank stub: configurable per-subtest via the captured handler var.
	var (
		mbHandler   http.HandlerFunc
		lastRequest *http.Request
		lastBody    []byte
	)
	mbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/merchant/pubkey" {
			_, _ = w.Write(pubPayload2)
			return
		}
		body, _ := io.ReadAll(r.Body)
		lastRequest = r.Clone(context.Background())
		lastBody = body
		// Re-attach the body for the inner handler.
		r.Body = io.NopCloser(bytes.NewReader(body))
		if mbHandler != nil {
			mbHandler(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"invoiceId":"inv-default","pageUrl":"https://pay.example/inv-default"}`))
	}))
	main.Cleanup(mbServer.Close)

	a := testapp.New(main, dataDir, func(cfg *app.Config) {
		cfg.Monobank.ServiceURL = mbServer.URL
		cfg.RateLimit = -1
	})
	a.Start()

	const reqBody = `{"items": [{"product_id": "widget", "qty": 1}], "lang": "en", "first_name": "A", "last_name": "B", "phone": "1", "email": "a@b", "country": "us", "city": "X", "address": "Y"}`

	main.Run("HappyPath", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		mbHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"invoiceId":"inv-1","pageUrl":"https://pay.example/inv-1"}`))
		}

		resp, err := http.Post(a.URL("/orders"), "application/json", bytes.NewReader([]byte(reqBody)))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusCreated, resp.StatusCode)
		body, _ := io.ReadAll(resp.Body)
		assert.JSONEq(t, `{"payment_url":"https://pay.example/inv-1"}`, string(body))

		// DB assertions.
		pool, err := pgxpool.New(t.Context(), a.DSN())
		require.NoError(t, err)
		defer pool.Close()

		var status string
		var orderID string
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT id::text, status::text FROM orders`).Scan(&orderID, &status))
		assert.Equal(t, "awaiting_payment", status)

		var invoiceID, pageURL, currency string
		var amount int
		require.NoError(t, pool.QueryRow(t.Context(),
			`SELECT id, page_url, amount, currency FROM order_invoices WHERE order_id = $1`, orderID,
		).Scan(&invoiceID, &pageURL, &amount, &currency))
		assert.Equal(t, "inv-1", invoiceID)
		assert.Equal(t, "https://pay.example/inv-1", pageURL)
		assert.Equal(t, 4999, amount)
		assert.Equal(t, "USD", currency)

		var historyCount int
		require.NoError(t, pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM order_history WHERE order_id = $1`, orderID,
		).Scan(&historyCount))
		assert.Equal(t, 2, historyCount)
	})

	main.Run("MonobankReturns500", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		mbHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}

		resp, err := http.Post(a.URL("/orders"), "application/json", bytes.NewReader([]byte(reqBody)))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusBadGateway, resp.StatusCode)
		body, _ := io.ReadAll(resp.Body)
		assert.JSONEq(t, `{"error":"bad gateway"}`, string(body))

		pool, err := pgxpool.New(t.Context(), a.DSN())
		require.NoError(t, err)
		defer pool.Close()

		var status string
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT status::text FROM orders`).Scan(&status))
		assert.Equal(t, "new", status)

		var invCount int
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT COUNT(*) FROM order_invoices`).Scan(&invCount))
		assert.Equal(t, 0, invCount)

		var historyCount int
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT COUNT(*) FROM order_history`).Scan(&historyCount))
		assert.Equal(t, 1, historyCount)
	})

	main.Run("MonobankReturnsErrCode", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		mbHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"errCode":"limit_exceeded","errText":"too many"}`))
		}

		resp, err := http.Post(a.URL("/orders"), "application/json", bytes.NewReader([]byte(reqBody)))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusBadGateway, resp.StatusCode)
		body, _ := io.ReadAll(resp.Body)
		assert.JSONEq(t, `{"error":"bad gateway"}`, string(body))

		pool, err := pgxpool.New(t.Context(), a.DSN())
		require.NoError(t, err)
		defer pool.Close()

		var status string
		require.NoError(t, pool.QueryRow(t.Context(), `SELECT status::text FROM orders`).Scan(&status))
		assert.Equal(t, "new", status)
	})

	main.Run("RequestShape", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		mbHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"invoiceId":"inv-rs","pageUrl":"https://pay.example/inv-rs"}`))
		}

		resp, err := http.Post(a.URL("/orders"), "application/json", bytes.NewReader([]byte(reqBody)))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		// Inspect what the handler sent to the Monobank stub.
		require.NotNil(t, lastRequest)
		assert.Equal(t, "test-key", lastRequest.Header.Get("X-Token"))
		var body struct {
			Amount           int    `json:"amount"`
			Ccy              int    `json:"ccy"`
			RedirectURL      string `json:"redirectUrl"`
			MerchantPaymInfo struct {
				Reference   string `json:"reference"`
				Destination string `json:"destination"`
			} `json:"merchantPaymInfo"`
		}
		require.NoError(t, json.Unmarshal(lastBody, &body))
		assert.Equal(t, 4999, body.Amount)
		assert.Equal(t, 840, body.Ccy)
		assert.NotEmpty(t, body.MerchantPaymInfo.Reference)
		assert.Contains(t, body.RedirectURL, "order_id=")
	})

	main.Run("RequestShapeWithPromoCode", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		mbHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"invoiceId":"inv-promo","pageUrl":"https://pay.example/inv-promo"}`))
		}

		promoBody := `{"items": [{"product_id": "widget", "qty": 1}], "lang": "en", "promo_code": "SAVE15", "first_name": "A", "last_name": "B", "phone": "1", "email": "a@b", "country": "us", "city": "X", "address": "Y"}`
		resp, err := http.Post(a.URL("/orders"), "application/json", bytes.NewReader([]byte(promoBody)))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		var body struct {
			Amount           int `json:"amount"`
			MerchantPaymInfo struct {
				BasketOrder []struct {
					Sum int `json:"sum"`
				} `json:"basketOrder"`
			} `json:"merchantPaymInfo"`
		}
		require.NoError(t, json.Unmarshal(lastBody, &body))
		assert.Equal(t, 4200, body.Amount)
		require.Len(t, body.MerchantPaymInfo.BasketOrder, 1)
		assert.Equal(t, 4200, body.MerchantPaymInfo.BasketOrder[0].Sum)
	})

	main.Run("RequestShapeWithCart", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		mbHandler = func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"invoiceId":"inv-cart","pageUrl":"https://pay.example/inv-cart"}`))
		}

		cartBody := `{"items": [{"product_id": "widget", "qty": 3}, {"product_id": "widget", "qty": 1, "attributes": {"display_color": "red"}}], "lang": "en", "promo_code": "SAVE15", "first_name": "A", "last_name": "B", "phone": "2", "email": "a@b", "country": "us", "city": "X", "address": "Y"}`
		resp, err := http.Post(a.URL("/orders"), "application/json", bytes.NewReader([]byte(cartBody)))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		type line struct {
			Name  string `json:"name"`
			Qty   int    `json:"qty"`
			Sum   int    `json:"sum"`
			Total int    `json:"total"`
			Code  string `json:"code"`
		}
		var body struct {
			Amount           int `json:"amount"`
			MerchantPaymInfo struct {
				BasketOrder []line `json:"basketOrder"`
			} `json:"merchantPaymInfo"`
		}
		require.NoError(t, json.Unmarshal(lastBody, &body))
		// 49.99 −15% → 42.00; 59.99 −15% → 51.00.
		assert.Equal(t, 4200*3+5100, body.Amount)
		assert.Equal(t, []line{
			{Name: "Widget", Qty: 3, Sum: 4200, Total: 12600, Code: "widget"},
			{Name: "Widget (Display color: Red)", Qty: 1, Sum: 5100, Total: 5100, Code: "widget"},
		}, body.MerchantPaymInfo.BasketOrder)
	})
}

func TestCreateOrder_DBFailure(t *testing.T) {
	dataDir := makeDataDir(t)

	pubPayload3 := pubKeyPayload(t)

	mbServer3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/merchant/pubkey" {
			_, _ = w.Write(pubPayload3)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"invoiceId":"inv-db-fail","pageUrl":"https://pay.example/inv-db-fail"}`))
	}))
	t.Cleanup(mbServer3.Close)

	a := testapp.New(t, dataDir, func(cfg *app.Config) {
		cfg.Monobank.ServiceURL = mbServer3.URL
		cfg.RateLimit = -1
	})
	a.Start()

	truncateOrders(t, a.DSN())

	// Make INSERT fail by temporarily renaming the table. Restore on cleanup so
	// reruns (against a persistent postgres container) start from a clean slate.
	pool, err := pgxpool.New(context.Background(), a.DSN())
	require.NoError(t, err)

	_, err = pool.Exec(context.Background(), "ALTER TABLE orders RENAME TO orders_disabled")
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "ALTER TABLE orders_disabled RENAME TO orders")
		pool.Close()
	})

	body, _ := json.Marshal(map[string]any{
		"items":      []map[string]any{{"product_id": "widget", "qty": 1}},
		"lang":       "en",
		"first_name": "A",
		"last_name":  "B",
		"phone":      "1",
		"email":      "a@b.com",
		"country":    "ua",
		"city":       "C",
		"address":    "D",
	})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.URL("/orders"), bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
}

func TestCreateOrder_Telegram(main *testing.T) {
	dataDir := makeDataDir(main)

	pubPayload := pubKeyPayload(main)
	mbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/merchant/pubkey" {
			_, _ = w.Write(pubPayload)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"invoiceId":"inv-tg","pageUrl":"https://pay.example/inv-tg"}`))
	}))
	main.Cleanup(mbServer.Close)

	tgSrv, tgCh := newTelegramStub(main)

	a := testapp.New(main, dataDir, func(cfg *app.Config) {
		cfg.Monobank.ServiceURL = mbServer.URL
		cfg.RateLimit = -1
		cfg.Telegram = app.TelegramConfig{
			Token:      "test-token",
			ChatID:     "@simshop-test",
			ServiceURL: tgSrv.URL,
		}
	})
	a.Start()

	body := []byte(`{"items": [{"product_id": "widget", "qty": 1}], "lang": "en", "first_name": "Іван", "last_name": "Іваненко", "phone": "+380501234567", "email": "ivan@example.com", "country": "ua", "city": "Київ", "address": "Відділення №5", "notes": "Please ship after Friday"}`)

	main.Run("EmitsNewAndAwaitingPaymentMessages", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		// Drain any leftover messages from earlier subtests.
		drainTGChannel(tgCh)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.URL("/orders"), bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		first := waitForTGRequest(t, tgCh, 2*time.Second)
		assert.Equal(t, "/bottest-token/sendMessage", first.Path)
		assert.Equal(t, "@simshop-test", first.ChatID)
		assert.Equal(t, "MarkdownV2", first.ParseMode)
		assert.Contains(t, first.Text, "*New order* `")
		assert.Contains(t, first.Text, "*Product:* widget")
		assert.Contains(t, first.Text, "*Customer:* Іван Іваненко")
		assert.Contains(t, first.Text, `*Phone:* \+380501234567`)
		assert.Contains(t, first.Text, `*Email:* ivan@example\.com`)
		assert.Contains(t, first.Text, "*Delivery:* UA, Київ, Відділення №5")
		assert.Contains(t, first.Text, "*Customer note:* Please ship after Friday")

		second := waitForTGRequest(t, tgCh, 2*time.Second)
		assert.Equal(t, "@simshop-test", second.ChatID)
		assert.Contains(t, second.Text, "— *awaiting\\_payment*")
		// Slim format: no full-info fields.
		assert.NotContains(t, second.Text, "Product:")
		assert.NotContains(t, second.Text, "Total:")
	})
}

func TestCreateOrder_TelegramDisabled(main *testing.T) {
	dataDir := makeDataDir(main)

	pubPayload := pubKeyPayload(main)
	mbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/merchant/pubkey" {
			_, _ = w.Write(pubPayload)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"invoiceId":"inv-disabled","pageUrl":"https://pay.example/inv-disabled"}`))
	}))
	main.Cleanup(mbServer.Close)

	// Stub is wired in case the production code regresses and hits Telegram
	// with empty config; we'll assert it received zero requests.
	tgSrv, tgCh := newTelegramStub(main)
	_ = tgSrv

	a := testapp.New(main, dataDir, func(cfg *app.Config) {
		cfg.Monobank.ServiceURL = mbServer.URL
		cfg.RateLimit = -1
		// Telegram intentionally zero-valued → notifier disabled.
	})
	a.Start()

	body := []byte(`{"items": [{"product_id": "widget", "qty": 1}], "lang": "en", "first_name": "a", "last_name": "b", "phone": "+1", "email": "a@b", "country": "ua", "city": "c", "address": "d"}`)

	main.Run("NoTelegramRequestsWhenConfigEmpty", func(t *testing.T) {
		truncateOrders(t, a.DSN())
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, a.URL("/orders"), bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		require.Equal(t, http.StatusCreated, resp.StatusCode)

		// Wait long enough that a misconfigured production code path would
		// have fired both notifications by now.
		select {
		case got := <-tgCh:
			t.Fatalf("expected no Telegram requests when config empty, got %+v", got)
		case <-time.After(500 * time.Millisecond):
			// Pass: nothing arrived.
		}
	})
}
