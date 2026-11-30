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

	srv := api.New(repo, look, pool)
	log.Println("directory listening on :8081")
	log.Fatal(http.ListenAndServe(":8081", srv.Routes()))
}
