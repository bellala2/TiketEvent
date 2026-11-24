package model

import (
	"encoding/json"
	"time"
)

const (
	ActorUser   = "user"
	ActorSystem = "system"
	EntityEvent = "event"
	EntityOrder = "order"
)

type AuditEntry struct {
	ActorID    string
	ActorType  string
	EntityType string
	EntityID   string
	Action     string
	Before     any
	After      any
}

type AuditLog struct {
	ID         string          `json:"id"`
	ActorID    *string         `json:"actor_id"`
	ActorType  string          `json:"actor_type"`
	EntityType string          `json:"entity_type"`
	EntityID   string          `json:"entity_id"`
	Action     string          `json:"action"`
	Before     json.RawMessage `json:"before"`
	After      json.RawMessage `json:"after"`
	CreatedAt  time.Time       `json:"created_at"`
}

type AuditQuery struct {
	Page       int
	Limit      int
	EntityType string
	EntityID   string
	ActorID    string
	Action     string
}
