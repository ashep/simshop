package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/ashep/simshop/internal/order"
)

func TestAddOrderReceipt(main *testing.T) {
	resp := buildTestResponder(main)
	const orderID = "018f4e3a-0000-7000-8000-000000000099"
	const url = "https://r.example/1"

	doRequest := func(t *testing.T, svc *orderServiceMock, body string) *httptest.ResponseRecorder {
		t.Helper()
		h := &Handler{orders: svc, geo: &geoDetectorStub{}, resp: resp, l: zerolog.Nop()}
		r := httptest.NewRequest(http.MethodPost, "/orders/"+orderID+"/receipts", strings.NewReader(body))
		r.SetPathValue("id", orderID)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.AddOrderReceipt(w, r)
		return w
	}
	errorOf := func(t *testing.T, w *httptest.ResponseRecorder) string {
		t.Helper()
		var body map[string]string
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body["error"]
	}
	created := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	main.Run("Created", func(t *testing.T) {
		svc := &orderServiceMock{}
		defer svc.AssertExpectations(t)
		svc.On("AddReceipt", mock.Anything, orderID, "sale", url).
			Return(order.Receipt{ID: "018f4e3a-0000-7000-8000-0000000000aa", Kind: "sale", URL: url, CreatedAt: created}, nil)

		w := doRequest(t, svc, `{"kind":"sale","url":"`+url+`"}`)
		assert.Equal(t, http.StatusCreated, w.Code)
		assert.JSONEq(t, `{"id":"018f4e3a-0000-7000-8000-0000000000aa","kind":"sale","url":"`+url+`",`+
			`"created_at":"2026-12-20T10:00:00Z"}`, w.Body.String())
	})

	main.Run("TrimsURL", func(t *testing.T) {
		svc := &orderServiceMock{}
		defer svc.AssertExpectations(t)
		svc.On("AddReceipt", mock.Anything, orderID, "refund", url).
			Return(order.Receipt{ID: "r1", Kind: "refund", URL: url, CreatedAt: created}, nil)

		w := doRequest(t, svc, `{"kind":"refund","url":"  `+url+`\n"}`)
		assert.Equal(t, http.StatusCreated, w.Code)
	})

	for _, bad := range []string{
		"ftp://r.example/1", "https://", "not a url", "javascript:alert(1)", "",
		"https://r.example/a b", "https://a.example/x https://b.example/y", "https://r.example/a\\tb", "https://:443/x",
	} {
		main.Run("InvalidURL/"+bad, func(t *testing.T) {
			svc := &orderServiceMock{}
			w := doRequest(t, svc, `{"kind":"sale","url":"`+bad+`"}`)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Equal(t, "invalid url", errorOf(t, w))
			svc.AssertNotCalled(t, "AddReceipt", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}

	main.Run("OversizeURL", func(t *testing.T) {
		svc := &orderServiceMock{}
		w := doRequest(t, svc, `{"kind":"sale","url":"https://r.example/`+strings.Repeat("x", 500)+`"}`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		svc.AssertNotCalled(t, "AddReceipt", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	main.Run("BadKind", func(t *testing.T) {
		svc := &orderServiceMock{}
		w := doRequest(t, svc, `{"kind":"gift","url":"`+url+`"}`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "invalid kind", errorOf(t, w))
		svc.AssertNotCalled(t, "AddReceipt", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	})

	main.Run("BadJSON", func(t *testing.T) {
		svc := &orderServiceMock{}
		w := doRequest(t, svc, `not json`)
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Equal(t, "invalid request body", errorOf(t, w))
	})

	errCases := []struct {
		name   string
		err    error
		code   int
		reason string
	}{
		{"NotFound", order.ErrNotFound, http.StatusNotFound, "order not found"},
		{"NotAllowed", &order.ReceiptNotAllowedError{Status: "awaiting_payment"}, http.StatusConflict,
			"receipt not allowed in status awaiting_payment"},
		{"Duplicate", &order.DuplicateReceiptError{OrderID: "o2"}, http.StatusConflict,
			"receipt already added to order o2"},
	}
	for _, c := range errCases {
		main.Run(c.name, func(t *testing.T) {
			svc := &orderServiceMock{}
			defer svc.AssertExpectations(t)
			svc.On("AddReceipt", mock.Anything, orderID, "sale", url).Return(order.Receipt{}, c.err)

			w := doRequest(t, svc, `{"kind":"sale","url":"`+url+`"}`)
			assert.Equal(t, c.code, w.Code)
			assert.Equal(t, c.reason, errorOf(t, w))
		})
	}

	main.Run("ServiceErrorReturns500", func(t *testing.T) {
		svc := &orderServiceMock{}
		defer svc.AssertExpectations(t)
		svc.On("AddReceipt", mock.Anything, orderID, "sale", url).Return(order.Receipt{}, errors.New("boom"))

		w := doRequest(t, svc, `{"kind":"sale","url":"`+url+`"}`)
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})
}
