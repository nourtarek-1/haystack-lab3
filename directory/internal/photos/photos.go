package photos

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotAssigned      = errors.New("id was never assigned")
	ErrAlreadyCommitted = errors.New("photo already committed")
)

type Repo struct {
	pool *pgxpool.Pool
}

func NewRepo(pool *pgxpool.Pool) *Repo {
	return &Repo{pool: pool}
}

// ReserveID takes the next ID from the sequence and records it as pending,
// in one statement, so the directory knows it handed this ID out.
func (r *Repo) ReserveID(ctx context.Context) (int64, error) {
	var id int64
	err := r.pool.QueryRow(ctx,
		"INSERT INTO pending_ids (id) SELECT nextval('photos_id_seq') RETURNING id").Scan(&id)
	return id, err
}

// Commit moves a pending ID into photos. It runs in one transaction, so an ID
// cannot be committed without being assigned, or committed twice.
func (r *Repo) Commit(ctx context.Context, id int64, replicaA, replicaB string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) // no-op after a successful Commit

	tag, err := tx.Exec(ctx, "DELETE FROM pending_ids WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("clear pending %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		// Not pending: either already committed or never assigned.
		var exists bool
		if err := tx.QueryRow(ctx,
			"SELECT EXISTS (SELECT 1 FROM photos WHERE id = $1)", id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrAlreadyCommitted
		}
		return ErrNotAssigned
	}

	if _, err := tx.Exec(ctx,
		"INSERT INTO photos (id, replica_a, replica_b) VALUES ($1, $2, $3)",
		id, replicaA, replicaB); err != nil {
		return fmt.Errorf("record photo %d: %w", id, err)
	}
	return tx.Commit(ctx)
}
