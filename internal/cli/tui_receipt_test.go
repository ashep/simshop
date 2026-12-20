package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTUIReceipts(main *testing.T) {
	const (
		paidID     = "019e9de8-c3c0-7000-8000-000000000011"
		refundedID = "019e9de8-c3c0-7000-8000-000000000012"
		unpaidID   = "019e9de8-c3c0-7000-8000-000000000013"
	)
	orders := []Order{
		{ID: paidID, Status: "paid", FirstName: "Ivan", LastName: "Petrenko",
			Items: []OrderItem{{ProductID: "mug", Qty: 1}}, Price: 45000, Currency: "uah",
			CreatedAt: "2026-10-20T10:00:00Z"},
		{ID: refundedID, Status: "refunded", FirstName: "Olena", LastName: "Koval",
			Items: []OrderItem{{ProductID: "bowl", Qty: 1}}, Price: 99000, Currency: "uah",
			CreatedAt: "2026-10-21T10:00:00Z",
			Receipts: []OrderReceipt{{ID: "r1", Kind: "sale", URL: "https://r.example/s1",
				CreatedAt: "2026-10-21T11:00:00Z"}}},
		{ID: unpaidID, Status: "awaiting_payment", FirstName: "Taras", LastName: "Bondar",
			Items: []OrderItem{{ProductID: "cup", Qty: 1}}, Price: 30000, Currency: "uah",
			CreatedAt: "2026-10-22T10:00:00Z"},
	}

	type post struct {
		path string
		body map[string]string
	}
	type server struct {
		posts   []post
		patches int
		// reject, when set, is the {"error"} body of a 409 answer to every POST.
		reject string
	}

	start := func(t *testing.T, s *server) *tuiModel {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPatch:
				s.patches++
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "processing"})
			case http.MethodPost:
				var body map[string]string
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				s.posts = append(s.posts, post{path: r.URL.Path, body: body})
				if s.reject != "" {
					w.WriteHeader(http.StatusConflict)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": s.reject})
					return
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(OrderReceipt{ID: "rN", Kind: body["kind"], URL: body["url"],
					CreatedAt: "2026-12-20T10:00:00Z"})
			default:
				_ = json.NewEncoder(w).Encode(orders)
			}
		}))
		t.Cleanup(srv.Close)
		m := newTUIModel(context.Background(), &Shop{Name: "test", URL: srv.URL}, NewClient(srv.URL, "k"))
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		runCmd(m, m.load())
		return m
	}
	selectOrder := func(t *testing.T, m *tuiModel, id string) {
		t.Helper()
		for i, o := range m.visible {
			if o.ID == id {
				m.cursor = i
				return
			}
		}
		t.Fatalf("order %s not visible", id)
	}
	typeText := func(m *tuiModel, s string) {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	}
	submit := func(m *tuiModel) {
		_, cmd := m.Update(key("enter"))
		runCmd(m, cmd)
	}

	main.Run("c on paid order prompts for sale url", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, paidID)
		m.Update(key("c"))
		require.Equal(t, modeInput, m.mode, "a single allowed kind skips the picker")
		assert.Contains(t, m.View(), "sale receipt")
		typeText(m, "https://r.example/new")
		submit(m)

		require.Len(t, s.posts, 1)
		assert.Equal(t, "/orders/"+paidID+"/receipts", s.posts[0].path)
		assert.Equal(t, map[string]string{"kind": "sale", "url": "https://r.example/new"}, s.posts[0].body)
		assert.Equal(t, modeList, m.mode)
		assert.False(t, m.flashError)
		assert.Contains(t, m.flash, "sale receipt added")
	})

	main.Run("kind picker adds refund receipt", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, refundedID)
		m.Update(key("c"))
		require.Equal(t, modePicker, m.mode)
		assert.Equal(t, []string{"refund", "sale"}, m.pickerItems)
		m.Update(key("enter"))
		require.Equal(t, modeInput, m.mode)
		typeText(m, "https://r.example/back")
		submit(m)

		require.Len(t, s.posts, 1)
		assert.Equal(t, map[string]string{"kind": "refund", "url": "https://r.example/back"}, s.posts[0].body)
		assert.Zero(t, s.patches, "the kind picker must never change the status")
	})

	main.Run("kind picker second item picks sale", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, refundedID)
		m.Update(key("c"))
		m.Update(key("j"))
		m.Update(key("enter"))
		typeText(m, "https://r.example/late-sale")
		submit(m)
		require.Len(t, s.posts, 1)
		assert.Equal(t, "sale", s.posts[0].body["kind"])
		assert.Zero(t, s.patches)
	})

	main.Run("c not allowed", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, unpaidID)
		m.Update(key("c"))
		assert.Equal(t, modeList, m.mode)
		assert.True(t, m.flashError)
		assert.Equal(t, "no receipts allowed in awaiting_payment", m.flash)
	})

	main.Run("empty url keeps prompt open", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, paidID)
		m.Update(key("c"))
		typeText(m, "   ")
		submit(m)
		assert.Equal(t, modeInput, m.mode)
		assert.True(t, m.flashError)
		assert.Empty(t, s.posts)
	})

	main.Run("receipt prompt accepts long url", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, paidID)
		m.Update(key("c"))
		long := "https://r.example/" + strings.Repeat("a", 300)
		typeText(m, long)
		submit(m)
		require.Len(t, s.posts, 1)
		assert.Equal(t, long, s.posts[0].body["url"])
	})

	main.Run("receipt prompt never truncates a paste", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, paidID)
		m.Update(key("c"))
		long := "https://r.example/" + strings.Repeat("b", 600)
		typeText(m, long)
		submit(m)
		require.Len(t, s.posts, 1)
		assert.Equal(t, long, s.posts[0].body["url"], "the server, not the prompt, rejects over-long URLs")
	})

	main.Run("kind picker keeps its order when a refresh moves the cursor", func(t *testing.T) {
		s := &server{}
		m := start(t, s)
		selectOrder(t, m, refundedID)
		m.Update(key("c"))
		require.Equal(t, modePicker, m.mode)
		// A background refresh drops the refunded order from the visible list; the cursor falls to row 0.
		var rest []Order
		for _, o := range orders {
			if o.ID != refundedID {
				rest = append(rest, o)
			}
		}
		m.Update(ordersMsg{orders: rest})
		require.NotEqual(t, refundedID, m.visible[m.cursor].ID)
		m.Update(key("enter"))
		typeText(m, "https://r.example/after-refresh")
		submit(m)
		require.Len(t, s.posts, 1)
		assert.Equal(t, "/orders/"+refundedID+"/receipts", s.posts[0].path)
	})

	main.Run("status prompt keeps its limit after a receipt", func(t *testing.T) {
		m := start(t, &server{})
		selectOrder(t, m, paidID)
		m.Update(key("c"))
		m.Update(key("esc"))
		m.Update(key("s"))
		m.Update(key("enter"))
		require.Equal(t, modeInput, m.mode)
		assert.Equal(t, 200, m.input.CharLimit)
	})

	main.Run("receipt rejected shows server reason", func(t *testing.T) {
		s := &server{reject: "receipt not allowed in status cancelled"}
		m := start(t, s)
		selectOrder(t, m, paidID)
		m.Update(key("c"))
		typeText(m, "https://r.example/x")
		submit(m)
		assert.True(t, m.flashError)
		assert.Contains(t, m.flash, "receipt not allowed in status cancelled")
	})

	main.Run("detail shows receipts", func(t *testing.T) {
		m := start(t, &server{})
		selectOrder(t, m, refundedID)
		m.Update(key("enter"))
		require.Equal(t, modeDetail, m.mode)
		view := m.detail.View()
		assert.Contains(t, view, "Receipts")
		assert.Contains(t, view, "https://r.example/s1")
	})

	main.Run("receipt kinds per status", func(t *testing.T) {
		assert.Equal(t, []string{"sale"}, receiptKinds("paid"))
		assert.Equal(t, []string{"refund", "sale"}, receiptKinds("refunded"))
		assert.Empty(t, receiptKinds("cancelled"))
		assert.Empty(t, receiptKinds("awaiting_payment"))
	})
}
