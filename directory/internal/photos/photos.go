package photos

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Repo struct {
	pool *pgxpool.Pool
}

func NewRepo(pool *pgxpool.Pool) *Repo {
	return &Repo{pool: pool}
}

// ReserveID takes the next ID from the BIGSERIAL sequence. If the upload
// fails later, the ID is simply skipped, which leaves a harmless gap.
func (r *Repo) ReserveID(ctx context.Context) (int64, error) {
	var id int64
	err := r.pool.QueryRow(ctx, "SELECT nextval('photos_id_seq')").Scan(&id)
	return id, err
}

// Record saves the replica locations once both copies are written.
func (r *Repo) Record(ctx context.Context, id int64, replicaA, replicaB string) error {
	_, err := r.pool.Exec(ctx,
		"INSERT INTO photos (id, replica_a, replica_b) VALUES ($1, $2, $3)",
		id, replicaA, replicaB)
	if err != nil {
		return fmt.Errorf("record photo %d: %w", id, err)
	}
	return nil
}
