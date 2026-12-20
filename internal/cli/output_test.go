package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderOrders(main *testing.T) {
	main.Run("renders columns in order with short id and time", func(t *testing.T) {
		var buf bytes.Buffer
		err := RenderOrders(&buf, []Order{{
			ID: "019e9de8-c3c0-7000-8000-000000000001", Status: "paid", CreatedAt: "2026-06-06T17:08:33Z",
			Country: "us", Email: "a@b.com", Price: 1050, Currency: "usd",
			Items: []OrderItem{{ProductID: "p1", Qty: 1}, {ProductID: "p2", Qty: 3}},
		}})
		require.NoError(t, err)
		out := buf.String()

		header := strings.SplitN(out, "\n", 2)[0]
		assert.Equal(t, []string{"ID", "STATUS", "CREATED", "PRODUCT", "EMAIL", "TOTAL"}, strings.Fields(header))
		assert.NotContains(t, out, "COUNTRY")

		assert.Contains(t, out, "019e9de8-c3c0")
		assert.NotContains(t, out, "019e9de8-c3c0-7000")
		assert.Contains(t, out, "2026-06-06 17:08:33")
		assert.Contains(t, out, "p1, p2 ×3")
		assert.Contains(t, out, "a@b.com")
		assert.Contains(t, out, "10.50 USD")
	})

	main.Run("renders negative total without malformed fraction", func(t *testing.T) {
		var buf bytes.Buffer
		err := RenderOrders(&buf, []Order{{ID: "r1", Status: "refunded", Price: -150, Currency: "usd"}})
		require.NoError(t, err)
		assert.Contains(t, buf.String(), "-1.50 USD")
	})
}

func TestFormatTime(main *testing.T) {
	main.Run("reformats RFC3339 to date-time with seconds", func(t *testing.T) {
		assert.Equal(t, "2026-06-06 17:08:33", formatTime("2026-06-06T17:08:33Z"))
	})
	main.Run("drops microseconds, keeps seconds, handles offsets", func(t *testing.T) {
		assert.Equal(t, "2026-06-06 17:08:33", formatTime("2026-06-06T17:08:33.123456+00:00"))
	})
	main.Run("passes through unparseable input", func(t *testing.T) {
		assert.Equal(t, "not-a-time", formatTime("not-a-time"))
		assert.Equal(t, "", formatTime(""))
	})
}

func TestShortID(main *testing.T) {
	main.Run("keeps the first two uuid groups", func(t *testing.T) {
		assert.Equal(t, "019e9de8-c3c0", shortID("019e9de8-c3c0-7000-8000-000000000001"))
	})
	main.Run("leaves short ids intact", func(t *testing.T) {
		assert.Equal(t, "o1", shortID("o1"))
	})
}

func TestRenderOrderDetail(main *testing.T) {
	main.Run("renders receipts", func(t *testing.T) {
		var buf bytes.Buffer
		err := RenderOrderDetail(&buf, &Order{
			ID: "o1", Status: "refunded", Price: 2000, Currency: "eur",
			Receipts: []OrderReceipt{
				{Kind: "sale", URL: "https://r.example/s1", CreatedAt: "2026-12-20T10:00:00Z"},
				{Kind: "refund", URL: "https://r.example/r1", CreatedAt: "2026-12-21T10:00:00Z"},
			},
		})
		require.NoError(t, err)
		out := buf.String()
		assert.Contains(t, out, "Receipts:")
		assert.Contains(t, out, "2026-12-20 10:00:00  sale  https://r.example/s1")
		assert.Contains(t, out, "2026-12-21 10:00:00  refund  https://r.example/r1")
	})

	main.Run("omits receipts block without receipts", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, RenderOrderDetail(&buf, &Order{ID: "o1", Status: "paid"}))
		assert.NotContains(t, buf.String(), "Receipts:")
	})

	main.Run("renders key fields and attrs", func(t *testing.T) {
		var buf bytes.Buffer
		err := RenderOrderDetail(&buf, &Order{
			ID: "o1", Status: "shipped", FirstName: "Ann", LastName: "Lee",
			Price: 2000, Currency: "eur", Country: "de",
			Items: []OrderItem{{ProductID: "tee", Qty: 2, Price: 1000, Attrs: []OrderAttr{{Name: "Size", Value: "L"}}}},
		})
		require.NoError(t, err)
		out := buf.String()
		assert.Contains(t, out, "o1")
		assert.Contains(t, out, "shipped")
		assert.Contains(t, out, "Ann Lee")
		assert.Contains(t, out, "tee ×2  20.00 EUR")
		assert.Contains(t, out, "Size")
		assert.Contains(t, out, "L")
		assert.Contains(t, out, "DE")
		assert.Contains(t, out, "20.00 EUR")
	})

	main.Run("renders promo line before total", func(t *testing.T) {
		code, pct, discount := "SPRING15", 15, 750
		var buf bytes.Buffer
		err := RenderOrderDetail(&buf, &Order{
			ID: "o1", Status: "paid", Price: 4249, Currency: "usd",
			PromoCode: &code, DiscountPercent: &pct, Discount: &discount,
		})
		require.NoError(t, err)
		out := buf.String()
		assert.Contains(t, out, "SPRING15 (−15%, −7.50 USD)")
		promoIdx := strings.Index(out, "Promo code:")
		require.GreaterOrEqual(t, promoIdx, 0)
		assert.Less(t, promoIdx, strings.Index(out, "Total:"))
	})

	main.Run("omits promo line without promo", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, RenderOrderDetail(&buf, &Order{ID: "o1", Status: "paid", Price: 4999, Currency: "usd"}))
		assert.NotContains(t, buf.String(), "Promo code:")
	})

	main.Run("formats timestamps to seconds without microseconds", func(t *testing.T) {
		var buf bytes.Buffer
		err := RenderOrderDetail(&buf, &Order{
			ID: "o1", Status: "shipped", Currency: "usd",
			CreatedAt: "2026-06-06T17:08:33.123456Z",
			UpdatedAt: "2026-06-06T17:09:01.987654Z",
			History: []OrderHistoryEntry{
				{Status: "new", CreatedAt: "2026-06-06T17:08:33.123456Z"},
			},
		})
		require.NoError(t, err)
		out := buf.String()
		assert.Contains(t, out, "2026-06-06 17:08:33")
		assert.Contains(t, out, "2026-06-06 17:09:01")
		assert.NotContains(t, out, ".123456")
		assert.NotContains(t, out, ".987654")
		assert.NotContains(t, out, "T17:08")
	})
}

func TestRenderShops(main *testing.T) {
	main.Run("marks default and masks api key", func(t *testing.T) {
		cfg, err := parseConfig([]byte(
			"s1:\n  url: https://1.example\n  api_key: supersecret\n" +
				"s2:\n  url: https://2.example\n  api_key: k2\n  default: true\n"))
		require.NoError(t, err)

		var buf bytes.Buffer
		require.NoError(t, RenderShops(&buf, cfg))
		out := buf.String()
		assert.Contains(t, out, "s1")
		assert.Contains(t, out, "s2")
		assert.Contains(t, out, "(default)")
		assert.NotContains(t, out, "supersecret")
		assert.NotContains(t, out, "k2")
		assert.Contains(t, out, "<hidden>")
	})
}

func TestRenderJSON(main *testing.T) {
	main.Run("marshals indented", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, RenderJSON(&buf, map[string]int{"a": 1}))
		assert.Contains(t, buf.String(), "\"a\": 1")
	})
}
