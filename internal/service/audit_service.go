package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/bellala2/TiketEvent/internal/model"
)

type AuditReader interface {
	List(ctx context.Context, q model.AuditQuery) ([]model.AuditLog, int, error)
}

type AuditService struct {
	audits AuditReader
}

func NewAuditService(audits AuditReader) *AuditService {
	return &AuditService{audits: audits}
}

func (s *AuditService) List(ctx context.Context, q model.AuditQuery) ([]model.AuditLog, *model.Meta, error) {
	var details []model.FieldError

	if q.EntityType != "" && q.EntityType != model.EntityEvent && q.EntityType != model.EntityOrder {
		details = append(details, model.FieldError{Field: "entity_type", Message: "harus event atau order"})
	}
	if q.EntityID != "" {
		if id, err := uuid.Parse(q.EntityID); err != nil {
			details = append(details, model.FieldError{Field: "entity_id", Message: "harus berupa UUID"})
		} else {
			q.EntityID = id.String()
		}
	}
	if q.ActorID != "" {
		if id, err := uuid.Parse(q.ActorID); err != nil {
			details = append(details, model.FieldError{Field: "actor_id", Message: "harus berupa UUID"})
		} else {
			q.ActorID = id.String()
		}
	}
	if len(details) > 0 {
		return nil, nil, NewValidationError("Parameter query tidak valid", details...)
	}

	logs, total, err := s.audits.List(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	return logs, newMeta(q.Page, q.Limit, total), nil
}
