package photos

import (
	"context"
	"fmt"
	"log"
)

// MarkDeleted sets the tombstone flag. The row stays, so the record of the
// photo's locations is kept until compaction.
func (r *Repo) MarkDeleted(ctx context.Context, id int64) error {
	tag, err := r.pool.Exec(ctx, "UPDATE photos SET deleted = true WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("mark deleted %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete updates the database first, then removes the cached copy.
func (l *Lookup) Delete(ctx context.Context, id int64) error {
	if err := l.repo.MarkDeleted(ctx, id); err != nil {
		return err
	}
	key := fmt.Sprintf("photo:%d", id)
	if err := l.cache.Del(ctx, key).Err(); err != nil {
		// The database already says deleted. The TTL will remove the stale entry.
		log.Printf("cache del %s: %v", key, err)
	}
	return nil
}
