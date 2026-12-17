package snapshot

import (
	"bytes"
	"context"
	"runtime"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"
)

// Two snapshots of equal files hold one copy of each file's contents, and
// what a reader gets back is still its own copy.
func TestSnapshotsShareEqualFiles(t *testing.T) {
	body := bytes.Repeat([]byte("def run(ctx):\n    return 1\n"), 10)
	fsys := fstest.MapFS{"bundle.yaml": {Data: []byte("id: demo\n")}, "src/a.star": {Data: body}}
	a, diags := Take(context.Background(), fsys, Limits{})
	if diags != nil {
		t.Fatal(diags)
	}
	b, _ := Take(context.Background(), fsys, Limits{})
	fa, fb := a.Files()["src/a.star"], b.Files()["src/a.star"]
	if unsafe.SliceData(fa) != unsafe.SliceData(fb) || !bytes.Equal(fa, body) {
		t.Fatal("equal files were not shared")
	}
	got, err := a.FS().(interface{ ReadFile(string) ([]byte, error) }).ReadFile("src/a.star")
	if err != nil {
		t.Fatal(err)
	}
	got[0] = 'X'
	if fb[0] != 'd' {
		t.Fatal("a reader's copy aliases the shared contents")
	}
	other := fstest.MapFS{"bundle.yaml": {Data: []byte("id: demo\n")}, "src/a.star": {Data: append(bytes.Clone(body[:len(body)-1]), '2')}}
	c, _ := Take(context.Background(), other, Limits{})
	if unsafe.SliceData(c.Files()["src/a.star"]) == unsafe.SliceData(fa) {
		t.Fatal("different files were shared")
	}
}

// Shared contents leave the table once no snapshot holds them.
func TestSharedFilesAreReleased(t *testing.T) {
	data := bytes.Repeat([]byte("released-file-contents "), 8)
	func() { share(bytes.Clone(data)) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		sharedFiles.Lock()
		held := false
		for _, fs := range sharedFiles.buckets {
			for _, f := range fs {
				if p := f.data.Value(); p != nil && bytes.Equal(unsafe.Slice(p, f.size), data) {
					held = true
				}
			}
		}
		sharedFiles.Unlock()
		if !held {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("shared contents outlived every snapshot")
}
