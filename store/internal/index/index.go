// index.go
// Package index keeps the table of contents: where each photo is in the volume file.
package index

// Key identifies one stored photo at one size.
// For example, photo 5001's thumbnail is {ID: 5001, Variant: 0}.
type Key struct {
	ID      uint64
	Variant uint8
}

// Location says where one photo sits in the volume file.
type Location struct {
	Offset  int64  // where the photo's record starts
	Size    uint32 // the length of the photo's data
	Deleted bool   // true once the photo has been deleted
}

// Index is the in-memory table of contents.
type Index struct {
	entries map[Key]Location
}

// New creates an empty index.
func New() *Index {
	return &Index{entries: make(map[Key]Location)}
}

// Put records where a photo is stored.
func (idx *Index) Put(k Key, loc Location) {
	idx.entries[k] = loc
}

// Get finds where a photo is stored.
// The second value is false if the photo is unknown.
func (idx *Index) Get(k Key) (Location, bool) {
	loc, ok := idx.entries[k]
	return loc, ok
}
