package main

import (
	"context"
	"fmt"
	"log"

	"haystack/directory/internal/db"
	"haystack/directory/internal/photos"
)

// fakeStores pretends to be the photo stores. It prints each write
// instead of storing bytes, so the directory can be tested alone.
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

	up := photos.NewUploader(photos.NewRepo(pool), fakeStores{}, "store1", "store2")
	id, err := up.Upload(ctx, []byte("fake photo bytes"))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("uploaded id", id)
}
