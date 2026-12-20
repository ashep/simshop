package order

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestInvoiceStatusToOrderStatus(main *testing.T) {
	cases := []struct {
		in  string
		out string
		ok  bool
	}{
		{InvoiceStatusProcessing, "payment_processing", true},
		{InvoiceStatusHold, "payment_hold", true},
		{InvoiceStatusPaid, "paid", true},
		{InvoiceStatusFailed, "cancelled", true},
		{InvoiceStatusReversed, "refunded", true},
		{"unknown", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		main.Run(c.in, func(t *testing.T) {
			got, ok := InvoiceStatusToOrderStatus(c.in)
			assert.Equal(t, c.out, got)
			assert.Equal(t, c.ok, ok)
		})
	}
}

func TestShouldApplyInvoiceTransition(main *testing.T) {
	cases := []struct {
		current   string
		candidate string
		want      bool
	}{
		// Pre-paid cluster: invoice events drive the lifecycle freely.
		{"awaiting_payment", "payment_processing", true},
		{"awaiting_payment", "paid", true},
		{"awaiting_payment", "cancelled", true},
		{"payment_processing", "payment_hold", true},
		{"payment_processing", "paid", true},
		{"payment_hold", "paid", true},
		{"payment_processing", "cancelled", true},

		// Retry after failure: cancelled is re-enterable.
		{"cancelled", "payment_processing", true},
		{"cancelled", "payment_hold", true},
		{"cancelled", "paid", true},
		{"cancelled", "cancelled", false}, // idempotent

		// Idempotent.
		{"paid", "paid", false},
		{"awaiting_payment", "awaiting_payment", false},

		// paid is stable against payment_* and cancelled — only refunded moves it forward.
		{"paid", "payment_processing", false},
		{"paid", "cancelled", false},
		{"paid", "refunded", true},

		// Fulfillment is operator-owned: invoice events do not downgrade or move it
		// (except refunded, which always wins).
		{"processing", "cancelled", false},
		{"processing", "paid", false},
		{"processing", "payment_processing", false},
		{"processing", "refunded", true},
		{"shipped", "cancelled", false},
		{"shipped", "refunded", true},
		{"delivered", "refunded", true},

		// refunded is terminal.
		{"refunded", "paid", false},
		{"refunded", "refunded", false},
		{"refunded", "payment_processing", false},
	}
	for _, c := range cases {
		main.Run(c.current+"_"+c.candidate, func(t *testing.T) {
			assert.Equal(t, c.want, ShouldApplyInvoiceTransition(c.current, c.candidate))
		})
	}
}

func TestShouldApplyOperatorTransition(main *testing.T) {
	cases := []struct {
		name    string
		current string
		target  string
		want    bool
	}{
		// Allowed transitions.
		{"PaidToProcessing", "paid", "processing", true},
		{"PaidToRefunded", "paid", "refunded", true},
		{"PaidToRefundRequested", "paid", "refund_requested", true},
		{"ProcessingToShipped", "processing", "shipped", true},
		{"ProcessingToRefunded", "processing", "refunded", true},
		{"ProcessingToRefundRequested", "processing", "refund_requested", true},
		{"ShippedToDelivered", "shipped", "delivered", true},
		{"ShippedToRefundRequested", "shipped", "refund_requested", true},
		{"DeliveredToRefundRequested", "delivered", "refund_requested", true},
		{"RefundRequestedToProcessing", "refund_requested", "processing", true},
		{"RefundRequestedToShipped", "refund_requested", "shipped", true},
		{"RefundRequestedToDelivered", "refund_requested", "delivered", true},
		{"RefundRequestedToReturned", "refund_requested", "returned", true},
		{"RefundRequestedToRefunded", "refund_requested", "refunded", true},
		{"ReturnedToRefunded", "returned", "refunded", true},

		// Equal current and target — idempotent (handler-level concern).
		{"EqualPaid", "paid", "paid", false},
		{"EqualShipped", "shipped", "shipped", false},
		{"EqualRefunded", "refunded", "refunded", false},

		// Operator must not drive the pre-paid cluster.
		{"NewToProcessing", "new", "processing", false},
		{"AwaitingPaymentToProcessing", "awaiting_payment", "processing", false},
		{"PaymentProcessingToProcessing", "payment_processing", "processing", false},
		{"PaymentHoldToProcessing", "payment_hold", "processing", false},
		{"CancelledToProcessing", "cancelled", "processing", false},

		// Operator cannot skip steps.
		{"PaidToShipped", "paid", "shipped", false},
		{"PaidToDelivered", "paid", "delivered", false},
		{"ProcessingToDelivered", "processing", "delivered", false},

		// Operator cannot move backwards.
		{"DeliveredToShipped", "delivered", "shipped", false},
		{"ShippedToProcessing", "shipped", "processing", false},
		{"ProcessingToPaid", "processing", "paid", false},

		// Refunded is terminal for forward-only transitions.
		{"RefundedToAnything", "refunded", "processing", false},
		{"RefundedToShipped", "refunded", "shipped", false},
		{"RefundedToCancelled", "refunded", "cancelled", false},

		// Operator may cancel from any other non-refunded state (override of the
		// forward-only matrix). Same-status repeat is idempotent (false).
		{"NewToCancelled", "new", "cancelled", true},
		{"AwaitingPaymentToCancelled", "awaiting_payment", "cancelled", true},
		{"PaymentProcessingToCancelled", "payment_processing", "cancelled", true},
		{"PaymentHoldToCancelled", "payment_hold", "cancelled", true},
		{"PaidToCancelled", "paid", "cancelled", true},
		{"ProcessingToCancelled", "processing", "cancelled", true},
		{"ShippedToCancelled", "shipped", "cancelled", true},
		{"DeliveredToCancelled", "delivered", "cancelled", true},
		{"RefundRequestedToCancelled", "refund_requested", "cancelled", true},
		{"ReturnedToCancelled", "returned", "cancelled", true},
		{"EqualCancelled", "cancelled", "cancelled", false},
	}
	for _, c := range cases {
		main.Run(c.name, func(t *testing.T) {
			got := ShouldApplyOperatorTransition(c.current, c.target)
			assert.Equal(t, c.want, got, "current=%q target=%q", c.current, c.target)
		})
	}
}

func TestReceiptAllowed(main *testing.T) {
	sale := map[string]bool{
		"paid": true, "processing": true, "shipped": true, "delivered": true,
		"refund_requested": true, "returned": true, "refunded": true,
	}
	refund := map[string]bool{"refund_requested": true, "returned": true, "refunded": true}
	statuses := []string{
		"new", "awaiting_payment", "payment_processing", "payment_hold", "paid", "processing",
		"cancelled", "shipped", "delivered", "refund_requested", "returned", "refunded",
	}
	for _, st := range statuses {
		main.Run(ReceiptKindSale+"/"+st, func(t *testing.T) {
			assert.Equal(t, sale[st], ReceiptAllowed(ReceiptKindSale, st))
		})
		main.Run(ReceiptKindRefund+"/"+st, func(t *testing.T) {
			assert.Equal(t, refund[st], ReceiptAllowed(ReceiptKindRefund, st))
		})
	}
	main.Run("UnknownKind", func(t *testing.T) {
		assert.False(t, ReceiptAllowed("x", "paid"))
	})
}
