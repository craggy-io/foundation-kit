package fsx_test

import (
	"bytes"
	"path/filepath"
	"sync"
	"testing"

	"github.com/craggy-io/foundation-kit/fsx"
)

// A reader racing a writer that replaces the file reads one whole version or
// the other, and never fails for having opened it mid-replace.
func TestReadFileWhileItIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.yaml")
	a, b := bytes.Repeat([]byte("a"), 4096), bytes.Repeat([]byte("b"), 4096)
	if err := fsx.WriteFile(path, a, 0o644); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			data := a
			if i%2 == 1 {
				data = b
			}
			if err := fsx.WriteFile(path, data, 0o644); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for range 2000 {
		got, err := fsx.ReadFile(path)
		if err != nil {
			t.Error(err)
			break
		}
		if !bytes.Equal(got, a) && !bytes.Equal(got, b) {
			t.Errorf("read a mixture of %d bytes", len(got))
			break
		}
	}
	close(stop)
	wg.Wait()
}
