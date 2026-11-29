package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"

	"haystack/directory/internal/api"
	"haystack/directory/internal/db"
	"haystack/directory/internal/photos"
)

// fakeStores stands in for the photo stores until Member 3's client exists.
type fakeStores struct{}

func (fakeStores) Put(ctx context.Context, store string, id int64, data []byte) error {
	fmt.Printf("put id=%d store=%s bytes=%d\n", id, store, len(data))
	return nil
}

func main() {
	ctx := context.Background()
	pool, err := db.Connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	repo := photos.NewRepo(pool)
	rdb := redis.NewClient(&redis.Options{Addr: "directory-cache:6379"})
	up := photos.NewUploader(repo, fakeStores{}, "store1", "store2")
	look := photos.NewLookup(repo, rdb, 5*time.Minute)

	srv := api.New(up, look, pool)
	log.Println("directory listening on :8081")
	log.Fatal(http.ListenAndServe(":8081", srv.Routes()))
}
