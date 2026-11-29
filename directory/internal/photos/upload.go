package photos

import (
	"context"
	"fmt"
)

// If a store write fails after the first succeeds, the first copy is orphaned. Option 1 accepts that,
// so the failure is wasted space, not broken reads. Write this in the report.

// StoreWriter sends one copy of a photo to a store. Member 3 provides the
// real implementation (probably an HTTP call); a fake works until then.
type StoreWriter interface {
	Put(ctx context.Context, store string, id int64, data []byte) error
}

type Uploader struct {
	repo   *Repo
	stores StoreWriter
	storeA string
	storeB string
}

func NewUploader(repo *Repo, stores StoreWriter, storeA, storeB string) *Uploader {
	return &Uploader{repo: repo, stores: stores, storeA: storeA, storeB: storeB}
}

// Upload follows option 1: write both copies, then record the row.
// The photo isn't visible to reads until the row exists.
func (u *Uploader) Upload(ctx context.Context, data []byte) (int64, error) {
	id, err := u.repo.ReserveID(ctx)
	if err != nil {
		return 0, fmt.Errorf("reserve id: %w", err)
	}

	if err := u.stores.Put(ctx, u.storeA, id, data); err != nil {
		return 0, fmt.Errorf("write to %s: %w", u.storeA, err)
	}
	if err := u.stores.Put(ctx, u.storeB, id, data); err != nil {
		// storeA now holds orphan bytes. Option 1 accepts this:
		// compaction reclaims them later.
		return 0, fmt.Errorf("write to %s: %w", u.storeB, err)
	}

	if err := u.repo.Record(ctx, id, u.storeA, u.storeB); err != nil {
		// Both copies exist but no row points to them: orphans again.
		return 0, err
	}
	return id, nil
}
