package snapshot

import (
	"bytes"
	"hash/maphash"
	"runtime"
	"sync"
	"unsafe"
	"weak"
)

// Snapshots never hand out the bytes they hold (ReadFile returns a copy), so
// snapshots of equal files share one copy of their contents. A host that
// loads the same bundles into many catalogs (one per lab, or per test) then
// holds each file once rather than once per load.
//
// Entries are weak: one lives as long as some snapshot holds its bytes, then
// its cleanup drops it from the table.
var sharedFiles = struct {
	sync.Mutex
	seed    maphash.Seed
	buckets map[uint64][]sharedFile
}{seed: maphash.MakeSeed(), buckets: map[uint64][]sharedFile{}}

type sharedFile struct {
	data weak.Pointer[byte]
	size int
}

// minShared is the smallest file worth sharing. The runtime may batch
// smaller pointer-free objects into one allocation, which keeps a weak
// pointer to them from ever clearing.
const minShared = 64

// share returns bytes equal to data, shared with every other snapshot that
// holds the same contents. The caller must not modify data afterwards.
func share(data []byte) []byte {
	if len(data) < minShared {
		return data
	}
	key := maphash.Bytes(sharedFiles.seed, data)
	sharedFiles.Lock()
	defer sharedFiles.Unlock()
	for _, f := range sharedFiles.buckets[key] {
		if f.size != len(data) {
			continue
		}
		if p := f.data.Value(); p != nil {
			if held := unsafe.Slice(p, f.size); bytes.Equal(held, data) {
				return held
			}
		}
	}
	// An exact-size copy: io.ReadAll leaves up to half its buffer unused.
	data = bytes.Clone(data)
	sharedFiles.buckets[key] = append(sharedFiles.buckets[key], sharedFile{weak.Make(&data[0]), len(data)})
	runtime.AddCleanup(&data[0], pruneSharedFiles, key)
	return data
}

func pruneSharedFiles(key uint64) {
	sharedFiles.Lock()
	defer sharedFiles.Unlock()
	kept := sharedFiles.buckets[key][:0]
	for _, f := range sharedFiles.buckets[key] {
		if f.data.Value() != nil {
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		delete(sharedFiles.buckets, key)
	} else {
		sharedFiles.buckets[key] = kept
	}
}
