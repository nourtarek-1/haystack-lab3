package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	"haystack/directory/internal/api"
	"haystack/directory/internal/db"
	"haystack/directory/internal/photos"
)

func main() {
	ctx := context.Background()
	pool, err := db.Connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	repo := photos.NewRepo(pool)
	cacheAddr := os.Getenv("CACHE_ADDR")
	if cacheAddr == "" {
		cacheAddr = "directory-cache:6379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: cacheAddr})
	look := photos.NewLookup(repo, rdb, 5*time.Minute)

	// Remove IDs that were assigned but never committed (failed uploads).
	// An upload takes at most ~40 s (4 store calls, 10 s timeout each), so
	// 10 minutes leaves a wide margin before a live upload could be swept.
	go sweepPending(ctx, repo, time.Minute, 10*time.Minute)

	srv := api.New(repo, look, pool)
	log.Println("directory listening on :8081")
	log.Fatal(http.ListenAndServe(":8081", srv.Routes()))
}

// sweepPending runs repo.SweepPending every interval. Errors are logged and
// retried on the next tick (for example while the database is restarting).
func sweepPending(ctx context.Context, repo *photos.Repo, every, maxAge time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for range ticker.C {
		n, err := repo.SweepPending(ctx, maxAge)
		if err != nil {
			log.Printf("pending sweep: %v", err)
			continue
		}
		if n > 0 {
			log.Printf("pending sweep: removed %d abandoned id(s)", n)
		}
	}
}
