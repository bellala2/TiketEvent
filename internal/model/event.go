package model

import (
	"encoding/json"
	"time"
)

const (
	EventStatusDraft     = "draft"
	EventStatusPublished = "published"
	EventStatusCancelled = "cancelled"
)

type Event struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Venue       string      `json:"venue"`
	StartAt     time.Time   `json:"start_at"`
	EndAt       time.Time   `json:"end_at"`
	Price       json.Number `json:"price"`
	Quota       int         `json:"quota"`
	Available   int         `json:"available"`
	Status      string      `json:"status"`
	Version     int         `json:"version"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

type EventRequest struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Venue       string      `json:"venue"`
	StartAt     string      `json:"start_at"`
	EndAt       string      `json:"end_at"`
	Price       json.Number `json:"price"`
	Quota       int         `json:"quota"`
	Version     int         `json:"version"` //put
}

// dataa masuuk
type CancelEventRequest struct {
	Reason string `json:"reason"`
}

// data keluar
type CancelEventResult struct {
	Event           Event `json:"event"`
	CancelledOrders int   `json:"cancelled_orders"`
}

// data mentah dari URL
type EventQuery struct {
	Page      int
	Limit     int
	Search    string
	Status    string
	StartFrom string
	StartTo   string
	Sort      string
	Order     string
}

// sudah divalidasi
type EventFilter struct {
	Search    string
	Status    string
	StartFrom *time.Time
	StartTo   *time.Time
	Sort      string
	Order     string
	Limit     int
	Offset    int
}
