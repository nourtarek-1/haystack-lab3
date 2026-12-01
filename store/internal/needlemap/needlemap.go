// needlemap.go
// Package needlemap keeps the table of contents: where each photo is in the volume file.
// This is the paper's "in-memory mapping" (it lives in RAM, nothing is saved to disk).
package needlemap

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

// Map is the in-memory table of contents.
// Capital M: it must be exported so the store package can use it.
type Map struct {
	entries map[Key]Location
}

// New creates an empty map.
func New() *Map {
	return &Map{entries: make(map[Key]Location)}
}

// Put records where a photo is stored.
func (idx *Map) Put(k Key, loc Location) {
	idx.entries[k] = loc
}

// Get finds where a photo is stored.
// The second value is false if the photo is unknown.
func (idx *Map) Get(k Key) (Location, bool) {
	loc, ok := idx.entries[k]
	return loc, ok
}
