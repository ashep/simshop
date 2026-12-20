-- Fiscal receipts issued for an order (sale after payment, refund when money goes back).
CREATE TABLE IF NOT EXISTS order_receipts
(
    id         uuid                        NOT NULL PRIMARY KEY DEFAULT uuidv7(),
    order_id   uuid                        NOT NULL REFERENCES orders (id),
    kind       TEXT                        NOT NULL CHECK (kind IN ('sale', 'refund')),
    url        TEXT                        NOT NULL,
    created_at TIMESTAMP WITHOUT TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS order_receipts_order_id_idx ON order_receipts (order_id);

-- A receipt belongs to exactly one order: the same link may not be attached twice anywhere.
CREATE UNIQUE INDEX IF NOT EXISTS order_receipts_url_idx ON order_receipts (url);
