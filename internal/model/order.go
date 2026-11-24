package model

import (
	"encoding/json"
	"time"
)

const (
	OrderStatusPending   = "pending"
	OrderStatusPaid      = "paid"
	OrderStatusCancelled = "cancelled"
	OrderStatusExpired   = "expired"
)

// OrderEvent adalah ringkasan event yang dibawa di dalam objek order.
type OrderEvent struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	StartAt time.Time `json:"start_at"`
}

// Order adalah objek order yang dipakai di SEMUA response order.
// PaidAt dan CancelledAt berupa pointer supaya bisa null di JSON.
type Order struct {
	ID          string      `json:"id"`
	UserID      string      `json:"user_id"`
	Event       OrderEvent  `json:"event"`
	Quantity    int         `json:"quantity"`
	UnitPrice   json.Number `json:"unit_price"`
	TotalPrice  json.Number `json:"total_price"`
	Status      string      `json:"status"`
	ExpiresAt   time.Time   `json:"expires_at"`
	PaidAt      *time.Time  `json:"paid_at"`
	CancelledAt *time.Time  `json:"cancelled_at"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// CreateOrderRequest: body POST /orders.
type CreateOrderRequest struct {
	EventID  string `json:"event_id"`
	Quantity int    `json:"quantity"`
}

// OrderQuery: query parameter mentah GET /orders.
type OrderQuery struct {
	Page    int
	Limit   int
	Status  string
	EventID string
	UserID  string
}

// OrderFilter: versi yang sudah divalidasi untuk repository.
type OrderFilter struct {
	UserID  string
	EventID string
	Status  string
	Limit   int
	Offset  int
}

// IdempotencyRecord adalah satu baris tabel idempotency_keys.
// ResponseStatus nil artinya request pertama MASIH diproses.
type IdempotencyRecord struct {
	RequestHash    string
	ResponseStatus *int
	ResponseBody   []byte
}
