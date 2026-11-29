package photos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

var ErrNotFound = errors.New("photo not found")

type Location struct {
	ID       int64  `json:"id"`
	ReplicaA string `json:"replica_a"`
	ReplicaB string `json:"replica_b"`
	Deleted  bool   `json:"deleted"`
}

// Find reads one row from PostgreSQL by primary key.
func (r *Repo) Find(ctx context.Context, id int64) (Location, error) {
	var loc Location
	// id=$1 means the id is the primary key index
	err := r.pool.QueryRow(ctx,
		"SELECT id, replica_a, replica_b, deleted FROM photos WHERE id = $1", id).
		Scan(&loc.ID, &loc.ReplicaA, &loc.ReplicaB, &loc.Deleted)
	if errors.Is(err, pgx.ErrNoRows) {
		return Location{}, ErrNotFound
	}
	if err != nil {
		return Location{}, fmt.Errorf("find photo %d: %w", id, err)
	}
	return loc, nil
}

type Lookup struct {
	repo   *Repo
	cache  *redis.Client
	ttl    time.Duration
	Hits   atomic.Int64
	Misses atomic.Int64
}

func NewLookup(repo *Repo, cache *redis.Client, ttl time.Duration) *Lookup {
	return &Lookup{repo: repo, cache: cache, ttl: ttl}
}

// Get is cache-aside: try Redis, fall back to PostgreSQL, then fill Redis.
func (l *Lookup) Get(ctx context.Context, id int64) (Location, error) {
	key := fmt.Sprintf("photo:%d", id)

	raw, err := l.cache.Get(ctx, key).Bytes()
	if err == nil {
		var loc Location
		if json.Unmarshal(raw, &loc) == nil {
			l.Hits.Add(1)
			return loc, nil
		}
	} else if !errors.Is(err, redis.Nil) {
		// Redis is down: log it and serve from the database instead.
		log.Printf("cache get %s: %v", key, err)
	}

	l.Misses.Add(1)
	loc, err := l.repo.Find(ctx, id)
	if err != nil {
		return Location{}, err
	}

	if raw, err := json.Marshal(loc); err == nil {
		if err := l.cache.Set(ctx, key, raw, l.ttl).Err(); err != nil {
			log.Printf("cache set %s: %v", key, err)
		}
	}
	return loc, nil
}
