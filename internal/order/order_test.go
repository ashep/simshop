package order

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type writerMock struct{ mock.Mock }

func (m *writerMock) Write(ctx context.Context, o Order) (string, error) {
	args := m.Called(ctx, o)
	return args.String(0), args.Error(1)
}

type readerMock struct{ mock.Mock }

func (m *readerMock) List(ctx context.Context, statuses []string) ([]Record, error) {
	args := m.Called(ctx, statuses)
	v, _ := args.Get(0).([]Record)
	return v, args.Error(1)
}

func (m *readerMock) GetByID(ctx context.Context, id string) (*Record, error) {
	args := m.Called(ctx, id)
	v, _ := args.Get(0).(*Record)
	return v, args.Error(1)
}

func (m *readerMock) GetStatus(ctx context.Context, id string) (string, error) {
	args := m.Called(ctx, id)
	return args.String(0), args.Error(1)
}

type invoiceWriterMock struct{ mock.Mock }

func (m *invoiceWriterMock) AttachInvoice(ctx context.Context, orderID string, inv Invoice) error {
	return m.Called(ctx, orderID, inv).Error(0)
}

type invoiceEventWriterMock struct{ mock.Mock }

func (m *invoiceEventWriterMock) RecordInvoiceEvent(ctx context.Context, evt InvoiceEvent) (string, error) {
	args := m.Called(ctx, evt)
	return args.String(0), args.Error(1)
}

type operatorWriterMock struct{ mock.Mock }

func (m *operatorWriterMock) UpdateStatusByOperator(
	ctx context.Context,
	orderID, target, note, trackingNumber string,
) (bool, error) {
	args := m.Called(ctx, orderID, target, note, trackingNumber)
	return args.Bool(0), args.Error(1)
}

func (m *operatorWriterMock) AddReceipt(ctx context.Context, orderID, kind, url string) (Receipt, error) {
	args := m.Called(ctx, orderID, kind, url)
	v, _ := args.Get(0).(Receipt)
	return v, args.Error(1)
}

// notifierMock satisfies order.Notifier and records each Notify call.
type notifierMock struct{ mock.Mock }

func (m *notifierMock) Notify(ctx context.Context, evt NotificationEvent) {
	m.Called(ctx, evt)
}

// Compile-time assertion that notifierMock satisfies the interface.
var _ Notifier = (*notifierMock)(nil)

func TestService(main *testing.T) {
	main.Run("SubmitDelegatesToWriterAndReturnsID", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		o := Order{Items: []Item{{ProductID: "widget", Qty: 1}}}
		w.On("Write", mock.Anything, o).Return("018f4e3a-0000-7000-8000-000000000001", nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		id, err := svc.Submit(context.Background(), o)
		require.NoError(t, err)
		assert.Equal(t, "018f4e3a-0000-7000-8000-000000000001", id)
		w.AssertExpectations(t)
	})

	main.Run("SubmitReturnsWriterError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		o := Order{Items: []Item{{ProductID: "widget", Qty: 1}}}
		w.On("Write", mock.Anything, o).Return("", errors.New("write failed"))

		svc := NewService(w, r, iw, iew, nil, nil)
		_, err := svc.Submit(context.Background(), o)
		assert.EqualError(t, err, "write failed")
		w.AssertExpectations(t)
	})

	main.Run("AttachInvoiceDelegatesToInvoiceWriter", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		inv := Invoice{Provider: "monobank", ID: "inv-1", PageURL: "https://pay/inv-1", Amount: 100, Currency: "UAH"}
		iw.On("AttachInvoice", mock.Anything, "order-1", inv).Return(nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		require.NoError(t, svc.AttachInvoice(context.Background(), "order-1", inv))
		iw.AssertExpectations(t)
	})

	main.Run("AttachInvoiceReturnsWriterError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		inv := Invoice{Provider: "monobank"}
		iw.On("AttachInvoice", mock.Anything, "order-1", inv).Return(errors.New("attach failed"))

		svc := NewService(w, r, iw, iew, nil, nil)
		assert.EqualError(t, svc.AttachInvoice(context.Background(), "order-1", inv), "attach failed")
		iw.AssertExpectations(t)
	})

	main.Run("ListDelegatesToReader", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		want := []Record{{ID: "018f4e3a-0000-7000-8000-000000000001", Items: []Item{{ProductID: "widget", Qty: 1}}}}
		r.On("List", mock.Anything, ([]string)(nil)).Return(want, nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		got, err := svc.List(context.Background(), nil)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		r.AssertExpectations(t)
	})

	main.Run("ListReturnsReaderError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		r.On("List", mock.Anything, ([]string)(nil)).Return(([]Record)(nil), errors.New("read failed"))

		svc := NewService(w, r, iw, iew, nil, nil)
		_, err := svc.List(context.Background(), nil)
		assert.EqualError(t, err, "read failed")
		r.AssertExpectations(t)
	})

	main.Run("ListForwardsStatusFilter", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		statuses := []string{"paid", "shipped"}
		want := []Record{{ID: "018f4e3a-0000-7000-8000-000000000002", Items: []Item{{ProductID: "widget", Qty: 1}}}}
		r.On("List", mock.Anything, statuses).Return(want, nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		got, err := svc.List(context.Background(), statuses)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		r.AssertExpectations(t)
	})

	main.Run("GetStatusDelegatesToReader", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("awaiting_payment", nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		got, err := svc.GetStatus(context.Background(), "order-1")
		require.NoError(t, err)
		assert.Equal(t, "awaiting_payment", got)
		r.AssertExpectations(t)
	})

	main.Run("GetStatusReturnsReaderError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		r.On("GetStatus", mock.Anything, "missing").Return("", ErrNotFound)

		svc := NewService(w, r, iw, iew, nil, nil)
		_, err := svc.GetStatus(context.Background(), "missing")
		assert.ErrorIs(t, err, ErrNotFound)
		r.AssertExpectations(t)
	})

	main.Run("RecordInvoiceEventDelegatesToWriter", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		evt := InvoiceEvent{
			OrderID:   "order-1",
			InvoiceID: "inv-1",
			Provider:  "monobank",
			Status:    InvoiceStatusPaid,
			Note:      "monobank: success",
			Payload:   json.RawMessage(`{"status":"success"}`),
		}
		iew.On("RecordInvoiceEvent", mock.Anything, evt).Return("paid", nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		require.NoError(t, svc.RecordInvoiceEvent(context.Background(), evt))
		iew.AssertExpectations(t)
	})

	main.Run("RecordInvoiceEventReturnsWriterError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		evt := InvoiceEvent{OrderID: "order-1", Status: InvoiceStatusPaid}
		iew.On("RecordInvoiceEvent", mock.Anything, evt).Return("", errors.New("record failed"))

		svc := NewService(w, r, iw, iew, nil, nil)
		assert.EqualError(t, svc.RecordInvoiceEvent(context.Background(), evt), "record failed")
		iew.AssertExpectations(t)
	})

	main.Run("SubmitDispatchesNotifyOnSuccess", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		o := Order{Items: []Item{{ProductID: "widget", Qty: 1}}}
		w.On("Write", mock.Anything, o).Return("018f4e3a-0000-7000-8000-000000000001", nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID: "018f4e3a-0000-7000-8000-000000000001",
			Status:  "new",
		}).Return()

		svc := NewService(w, r, iw, iew, nil, n)
		id, err := svc.Submit(context.Background(), o)
		require.NoError(t, err)
		assert.Equal(t, "018f4e3a-0000-7000-8000-000000000001", id)
		n.AssertExpectations(t)
	})

	main.Run("SubmitDoesNotNotifyOnError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		o := Order{Items: []Item{{ProductID: "widget", Qty: 1}}}
		w.On("Write", mock.Anything, o).Return("", errors.New("write failed"))

		svc := NewService(w, r, iw, iew, nil, n)
		_, err := svc.Submit(context.Background(), o)
		assert.Error(t, err)
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("SubmitWithNilNotifierDoesNotPanic", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		o := Order{Items: []Item{{ProductID: "widget", Qty: 1}}}
		w.On("Write", mock.Anything, o).Return("018f4e3a-0000-7000-8000-000000000099", nil)

		svc := NewService(w, r, iw, iew, nil, nil)
		id, err := svc.Submit(context.Background(), o)
		require.NoError(t, err)
		assert.Equal(t, "018f4e3a-0000-7000-8000-000000000099", id)
	})

	main.Run("AttachInvoiceDispatchesNotifyOnSuccess", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		inv := Invoice{Provider: "monobank", ID: "inv-1"}
		iw.On("AttachInvoice", mock.Anything, "order-1", inv).Return(nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID: "order-1",
			Status:  "awaiting_payment",
		}).Return()

		svc := NewService(w, r, iw, iew, nil, n)
		require.NoError(t, svc.AttachInvoice(context.Background(), "order-1", inv))
		n.AssertExpectations(t)
	})

	main.Run("AttachInvoiceDoesNotNotifyOnError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		inv := Invoice{Provider: "monobank"}
		iw.On("AttachInvoice", mock.Anything, "order-1", inv).Return(errors.New("attach failed"))

		svc := NewService(w, r, iw, iew, nil, n)
		assert.Error(t, svc.AttachInvoice(context.Background(), "order-1", inv))
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("RecordInvoiceEventDispatchesNotifyOnTransition", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		evt := InvoiceEvent{
			OrderID: "order-1",
			Status:  InvoiceStatusPaid,
			Note:    "monobank: success, finalAmount=100",
			Payload: json.RawMessage(`{"status":"success"}`),
		}
		iew.On("RecordInvoiceEvent", mock.Anything, evt).Return("paid", nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID: "order-1",
			Status:  "paid",
			Note:    "monobank: success, finalAmount=100",
		}).Return()

		svc := NewService(w, r, iw, iew, nil, n)
		require.NoError(t, svc.RecordInvoiceEvent(context.Background(), evt))
		n.AssertExpectations(t)
	})

	main.Run("RecordInvoiceEventDoesNotNotifyWhenNoTransition", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		evt := InvoiceEvent{
			OrderID: "order-1",
			Status:  InvoiceStatusProcessing,
			Payload: json.RawMessage(`{"status":"processing"}`),
		}
		iew.On("RecordInvoiceEvent", mock.Anything, evt).Return("", nil)

		svc := NewService(w, r, iw, iew, nil, n)
		require.NoError(t, svc.RecordInvoiceEvent(context.Background(), evt))
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("RecordInvoiceEventDoesNotNotifyOnError", func(t *testing.T) {
		w := &writerMock{}
		r := &readerMock{}
		iw := &invoiceWriterMock{}
		iew := &invoiceEventWriterMock{}
		n := &notifierMock{}
		evt := InvoiceEvent{OrderID: "order-1", Payload: json.RawMessage(`{}`)}
		iew.On("RecordInvoiceEvent", mock.Anything, evt).Return("", errors.New("record failed"))

		svc := NewService(w, r, iw, iew, nil, n)
		assert.Error(t, svc.RecordInvoiceEvent(context.Background(), evt))
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})
}

func TestServiceUpdateStatus(main *testing.T) {
	main.Run("ApplyForwardTransitionAndNotify", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("paid", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "processing", "starting", "").
			Return(true, nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID: "order-1",
			Status:  "processing",
			Note:    "starting",
		}).Return()

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "processing", "starting", "")
		require.NoError(t, err)
		assert.True(t, applied)
		r.AssertExpectations(t)
		ow.AssertExpectations(t)
		n.AssertExpectations(t)
	})

	main.Run("ShippedTransitionPropagatesTrackingNumber", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("processing", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "shipped", "", "TRK123").
			Return(true, nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID:        "order-1",
			Status:         "shipped",
			TrackingNumber: "TRK123",
		}).Return()

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "shipped", "", "TRK123")
		require.NoError(t, err)
		assert.True(t, applied)
		n.AssertExpectations(t)
	})

	main.Run("NonShippedTransitionDoesNotPopulateTracking", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("shipped", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "delivered", "", "").
			Return(true, nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID: "order-1",
			Status:  "delivered",
		}).Return()

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "delivered", "", "")
		require.NoError(t, err)
		assert.True(t, applied)
		n.AssertExpectations(t)
	})

	main.Run("NonShippedTransitionSuppressesProvidedTrackingNumber", func(t *testing.T) {
		// The handler validates that tracking_number is only set on shipped, but
		// the service is the last gate: even if a caller passes a non-empty value
		// for a non-shipped target, the dispatched NotificationEvent must NOT
		// carry it.
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("shipped", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "delivered", "", "ACCIDENTAL-TRK").
			Return(true, nil)
		n.On("Notify", mock.Anything, NotificationEvent{
			OrderID: "order-1",
			Status:  "delivered",
			// TrackingNumber intentionally empty — guard suppresses it.
		}).Return()

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "delivered", "", "ACCIDENTAL-TRK")
		require.NoError(t, err)
		assert.True(t, applied)
		n.AssertExpectations(t)
	})

	main.Run("IdempotentSameStatusReturnsAppliedFalseNoWriterNoNotify", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("shipped", nil)

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "shipped", "", "TRK123")
		require.NoError(t, err)
		assert.False(t, applied)
		ow.AssertNotCalled(t, "UpdateStatusByOperator", mock.Anything, mock.Anything,
			mock.Anything, mock.Anything, mock.Anything)
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("RuleRejectsTransition", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("paid", nil)

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "delivered", "", "")
		assert.ErrorIs(t, err, ErrTransitionNotAllowed)
		assert.False(t, applied)
		ow.AssertNotCalled(t, "UpdateStatusByOperator", mock.Anything, mock.Anything,
			mock.Anything, mock.Anything, mock.Anything)
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("WriterNotFoundPropagates", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		r.On("GetStatus", mock.Anything, "missing").Return("", ErrNotFound)

		svc := NewService(nil, r, nil, nil, ow, nil)
		applied, err := svc.UpdateStatus(context.Background(), "missing", "processing", "", "")
		assert.ErrorIs(t, err, ErrNotFound)
		assert.False(t, applied)
	})

	main.Run("WriterRaceNoOpDoesNotNotify", func(t *testing.T) {
		// Pre-lock GetStatus says "paid"; under the lock the writer finds the
		// order is already at "processing" and returns (false, nil).
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("paid", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "processing", "", "").
			Return(false, nil)

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "processing", "", "")
		require.NoError(t, err)
		assert.False(t, applied)
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("WriterTransitionNotAllowedPropagates", func(t *testing.T) {
		// Covers the writer's lock-time recheck: pre-lock rule passes, but the
		// writer rejects after acquiring its own lock (concurrent state change).
		r := &readerMock{}
		ow := &operatorWriterMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("paid", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "processing", "", "").
			Return(false, ErrTransitionNotAllowed)

		svc := NewService(nil, r, nil, nil, ow, nil)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "processing", "", "")
		assert.ErrorIs(t, err, ErrTransitionNotAllowed)
		assert.False(t, applied)
	})

	main.Run("WriterErrorPropagatesNoNotify", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("paid", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "processing", "", "").
			Return(false, errors.New("db down"))

		svc := NewService(nil, r, nil, nil, ow, n)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "processing", "", "")
		assert.EqualError(t, err, "db down")
		assert.False(t, applied)
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("NilNotifierDoesNotPanic", func(t *testing.T) {
		r := &readerMock{}
		ow := &operatorWriterMock{}
		r.On("GetStatus", mock.Anything, "order-1").Return("paid", nil)
		ow.On("UpdateStatusByOperator", mock.Anything, "order-1", "processing", "", "").
			Return(true, nil)

		svc := NewService(nil, r, nil, nil, ow, nil)
		applied, err := svc.UpdateStatus(context.Background(), "order-1", "processing", "", "")
		require.NoError(t, err)
		assert.True(t, applied)
	})
}

func TestNotificationEvent(main *testing.T) {
	main.Run("ZeroValue", func(t *testing.T) {
		evt := NotificationEvent{}
		assert.Equal(t, "", evt.OrderID)
		assert.Equal(t, "", evt.Status)
		assert.Equal(t, "", evt.Note)
		assert.Equal(t, "", evt.TrackingNumber)
	})
}

func TestPromoLabel(main *testing.T) {
	main.Run("FormatsCodePercentAndAmount", func(t *testing.T) {
		p := &Promo{Code: "SPRING15", Percent: 15, Discount: 37485}
		assert.Equal(t, "SPRING15 (−15%, −374.85 UAH)", p.Label("uah"))
	})

	main.Run("PadsCents", func(t *testing.T) {
		p := &Promo{Code: "TEN", Percent: 10, Discount: 705}
		assert.Equal(t, "TEN (−10%, −7.05 USD)", p.Label("USD"))
	})
}

func TestServiceAddReceipt(main *testing.T) {
	const id = "018f4e3a-0000-7000-8000-000000000001"
	const url = "https://r.example/1"

	main.Run("OK", func(t *testing.T) {
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		rcpt := Receipt{ID: "r1", Kind: ReceiptKindSale, URL: url}
		ow.On("AddReceipt", mock.Anything, id, ReceiptKindSale, url).Return(rcpt, nil)
		n.On("Notify", mock.Anything, NotificationEvent{OrderID: id, Receipt: &rcpt}).Return()

		svc := NewService(&writerMock{}, &readerMock{}, &invoiceWriterMock{}, &invoiceEventWriterMock{}, ow, n)
		got, err := svc.AddReceipt(context.Background(), id, ReceiptKindSale, url)
		require.NoError(t, err)
		assert.Equal(t, rcpt, got)
		ow.AssertExpectations(t)
		n.AssertExpectations(t)
	})

	main.Run("WriterErrorNoNotify", func(t *testing.T) {
		ow := &operatorWriterMock{}
		n := &notifierMock{}
		ow.On("AddReceipt", mock.Anything, id, ReceiptKindSale, url).
			Return(Receipt{}, &DuplicateReceiptError{OrderID: "o2"})

		svc := NewService(&writerMock{}, &readerMock{}, &invoiceWriterMock{}, &invoiceEventWriterMock{}, ow, n)
		_, err := svc.AddReceipt(context.Background(), id, ReceiptKindSale, url)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrReceiptDuplicate))
		assert.Equal(t, "receipt already added to order o2", err.Error())
		n.AssertNotCalled(t, "Notify", mock.Anything, mock.Anything)
	})

	main.Run("NotAllowedError", func(t *testing.T) {
		err := error(&ReceiptNotAllowedError{Status: "awaiting_payment"})
		assert.True(t, errors.Is(err, ErrReceiptNotAllowed))
		assert.False(t, errors.Is(err, ErrReceiptDuplicate))
		assert.Equal(t, "receipt not allowed in status awaiting_payment", err.Error())
	})

	main.Run("NilNotifier", func(t *testing.T) {
		ow := &operatorWriterMock{}
		ow.On("AddReceipt", mock.Anything, id, ReceiptKindRefund, url).
			Return(Receipt{ID: "r2", Kind: ReceiptKindRefund, URL: url}, nil)

		svc := NewService(&writerMock{}, &readerMock{}, &invoiceWriterMock{}, &invoiceEventWriterMock{}, ow, nil)
		_, err := svc.AddReceipt(context.Background(), id, ReceiptKindRefund, url)
		require.NoError(t, err)
	})
}
