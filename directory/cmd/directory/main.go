package main

import (
	"context"
	"log"
	"net/http"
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
	rdb := redis.NewClient(&redis.Options{Addr: "directory-cache:6379"})
	look := photos.NewLookup(repo, rdb, 5*time.Minute)

	srv := api.New(repo, look, pool)
	log.Println("directory listening on :8081")
	log.Fatal(http.ListenAndServe(":8081", srv.Routes()))
}
