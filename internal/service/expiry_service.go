package service

import (
	"context"
	"sort"
	"time"

	"github.com/bellala2/TiketEvent/internal/clock"
	"github.com/bellala2/TiketEvent/internal/model"
)

type ExpiryRepository interface {
	LockExpired(ctx context.Context, now time.Time, limit int) ([]model.Order, error)
	MarkExpired(ctx context.Context, id string) (*model.Order, error)
}

type TicketReleaser interface {
	ReleaseTickets(ctx context.Context, eventID string, qty int) error
}

type ExpiryService struct {
	orders ExpiryRepository
	stock  TicketReleaser
	audits AuditWriter
	tx     TxRunner
	clock  clock.Clock
}

func NewExpiryService(orders ExpiryRepository, stock TicketReleaser, audits AuditWriter, tx TxRunner, clk clock.Clock) *ExpiryService {
	return &ExpiryService{orders: orders, stock: stock, audits: audits, tx: tx, clock: clk}
}

func (s *ExpiryService) ExpireBatch(ctx context.Context, limit int) (int, error) {
	count := 0
	err := s.tx.WithTx(ctx, func(ctx context.Context) error {
		count = 0

		due, err := s.orders.LockExpired(ctx, s.clock.Now(), limit)
		if err != nil {
			return err
		}

		sort.Slice(due, func(i, j int) bool {
			if due[i].Event.ID != due[j].Event.ID {
				return due[i].Event.ID < due[j].Event.ID
			}
			return due[i].ID < due[j].ID
		})

		for _, before := range due {
			after, err := s.orders.MarkExpired(ctx, before.ID)
			if err != nil {
				return err
			}
			if err := s.stock.ReleaseTickets(ctx, before.Event.ID, before.Quantity); err != nil {
				return err
			}
			if err := s.audits.Create(ctx, model.AuditEntry{
				ActorType:  model.ActorSystem,
				EntityType: model.EntityOrder,
				EntityID:   before.ID,
				Action:     "expire",
				Before:     before,
				After:      after,
			}); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
