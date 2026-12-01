// writer.go
package volume // this file belongs to the "volume" package (the on-disk layer)

import "os" // os gives us files: open, write, sync, truncate, close

// Writer adds photos to the end of one volume file.
// The store has exactly one Writer for its volume file.
type Writer struct {
	f      *os.File // the open volume file (opened in append mode)
	path   string   // the file's path; needed to open a second handle for truncate and delete
	offset int64    // where the NEXT needle will start = the current end of the file
}

// OpenWriter opens the volume file at path, creating it if needed.
// Called once when the store starts, and again after compaction swaps files.
// Returns 2 values: the writer, and an error (nil if everything went well).
func OpenWriter(path string) (*Writer, error) {
	// O_CREATE: create the file if it doesn't exist (first run)
	// O_RDWR:   open for reading and writing
	// O_APPEND: EVERY write goes to the end of the file (append-only, enforced by the OS)
	// 0o644:    file permissions if it gets created (owner read/write, others read)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err // couldn't open: no writer, plus the reason
	}

	// Ask the OS how big the file is right now.
	st, err := f.Stat()
	if err != nil {
		f.Close()       // don't leak the open file
		return nil, err // no writer, plus the reason
	}

	// The next needle goes right after the existing data,
	// so the starting offset is the current file size.
	return &Writer{f: f, path: path, offset: st.Size()}, nil // writer ready, no error
}

// Append writes one needle (header + photo bytes) at the end and returns where it starts.
// Called by Store.Save while it holds the write lock.
// Returns 2 values: the offset where the needle starts, and an error.
func (w *Writer) Append(h Header, payload []byte) (int64, error) {
	rec := Encode(h, payload) // build the bytes: 32-byte header + payload
	start := w.offset         // this needle will start at the current end of the file

	// Write all the bytes in one call. Write returns 2 values: how many bytes it
	// wrote (ignored with _) and an error.
	if _, err := w.f.Write(rec); err != nil {
		// The write failed, maybe halfway. Cut the file back to where it was,
		// so no half needle is left. The _ = ignores truncateFile's own error.
		_ = truncateFile(w.path, start)
		return 0, err // no valid offset, plus the reason
	}

	// Write only put the bytes in the OS's memory (cache).
	// Sync forces them onto the physical disk and waits until that's done.
	if err := w.f.Sync(); err != nil {
		// Not confirmed on disk: remove it, like a failed write, so the file
		// and w.offset still agree and the next needle gets the right offset.
		_ = truncateFile(w.path, start)
		return 0, err
	}

	w.offset += int64(len(rec)) // the file's end moved forward by 32 + payload size
	return start, nil           // success: here's where the needle starts, no error
}

// truncateFile cuts the file at path back to size bytes (deletes everything after).
// It opens its own handle WITHOUT append mode, because Windows won't
// let an append-mode handle change the file's length.
func truncateFile(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0) // open for writing only, don't create
	if err != nil {
		return err
	}
	defer f.Close() // close this handle when the function ends, whatever happens

	if err := f.Truncate(size); err != nil { // cut the file to exactly size bytes
		return err
	}
	return f.Sync() // make the cut permanent on disk; return Sync's error (nil if OK)
}

// Truncate cuts the file back to size bytes AND moves the write position there.
// Recovery (Store.rebuild) uses this to remove a damaged needle left at the end by a crash.
func (w *Writer) Truncate(size int64) error {
	if err := truncateFile(w.path, size); err != nil {
		return err // the cut failed; offset stays as it was
	}
	w.offset = size // the next needle will be written where the broken one started
	return nil      // success
}

// MarkDeleted sets the deleted flag on the needle that starts at offset.
// Called by Store.Delete. Only ONE byte in the file changes.
// It opens its own handle WITHOUT append mode, because in append mode
// every write goes to the end, and we need to write in the middle.
func (w *Writer) MarkDeleted(offset int64) error {
	f, err := os.OpenFile(w.path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	// The flags byte is byte 13 of each needle header (see needle.go),
	// so it's at offset + 13 in the file. Write the value 1 (FlagDeleted) there.
	if _, err := f.WriteAt([]byte{FlagDeleted}, offset+13); err != nil {
		return err
	}
	return f.Sync() // make the delete permanent on disk before saying OK
}

// Close closes the volume file (on shutdown, or during the compaction swap).
func (w *Writer) Close() error {
	return w.f.Close() // return Close's error (nil if OK)
}
