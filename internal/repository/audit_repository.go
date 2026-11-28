package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/bellala2/TiketEvent/internal/model"
)

type AuditRepository struct {
	db *sql.DB
}

func NewAuditRepository(db *sql.DB) *AuditRepository {
	return &AuditRepository{db: db}
}

// toJSONParam mengubah snapshot menjadi teks JSON. nil dibiarkan nil (jadi NULL di database).
func toJSONParam(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// Create menulis satu baris audit log. Kalau dipanggil di dalam WithTx, baris ini
// berada di transaksi yang SAMA dengan perubahan datanya.
func (r *AuditRepository) Create(ctx context.Context, e model.AuditEntry) error {
	before, err := toJSONParam(e.Before)
	if err != nil {
		return fmt.Errorf("encode audit before: %w", err)
	}
	after, err := toJSONParam(e.After)
	if err != nil {
		return fmt.Errorf("encode audit after: %w", err)
	}

	var actor any // nil = NULL (dilakukan sistem)
	if e.ActorID != "" {
		actor = e.ActorID
	}

	const query = `
		INSERT INTO audit_logs (actor_id, actor_type, entity_type, entity_id, action, before, after)
		VALUES ($1::uuid, $2, $3, $4::uuid, $5, $6::jsonb, $7::jsonb)`

	if _, err := executor(ctx, r.db).ExecContext(ctx, query,
		actor, e.ActorType, e.EntityType, e.EntityID, e.Action, before, after); err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}

func (r *AuditRepository) List(ctx context.Context, q model.AuditQuery) ([]model.AuditLog, int, error) {
	var conds []string
	var args []any
	add := func(cond string, value any) {
		args = append(args, value)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}

	if q.EntityType != "" {
		add("entity_type = ?", q.EntityType)
	}
	if q.EntityID != "" {
		add("entity_id = ?::uuid", q.EntityID)
	}
	if q.ActorID != "" {
		add("actor_id = ?::uuid", q.ActorID)
	}
	if q.Action != "" {
		add("action = ?", q.Action)
	}

	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	db := executor(ctx, r.db)

	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count audit logs: %w", err)
	}

	listArgs := make([]any, 0, len(args)+2)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, q.Limit, (q.Page-1)*q.Limit)

	query := `SELECT id, actor_id, actor_type, entity_type, entity_id, action, before, after, created_at
		FROM audit_logs` + where +
		` ORDER BY created_at DESC, id DESC` +
		` LIMIT $` + strconv.Itoa(len(args)+1) +
		` OFFSET $` + strconv.Itoa(len(args)+2)

	rows, err := db.QueryContext(ctx, query, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list audit logs: %w", err)
	}
	defer func() {
    _ = rows.Close()
}()

	logs := []model.AuditLog{}
	for rows.Next() {
		var l model.AuditLog
		var actorID sql.NullString
		var before, after []byte
		if err := rows.Scan(&l.ID, &actorID, &l.ActorType, &l.EntityType, &l.EntityID,
			&l.Action, &before, &after, &l.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("scan audit log: %w", err)
		}
		if actorID.Valid {
			id := actorID.String
			l.ActorID = &id
		}
		if before != nil {
			l.Before = json.RawMessage(before)
		}
		if after != nil {
			l.After = json.RawMessage(after)
		}
		l.CreatedAt = utcSecond(l.CreatedAt)
		logs = append(logs, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate audit logs: %w", err)
	}
	return logs, total, nil
}
