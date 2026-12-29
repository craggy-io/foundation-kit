package bundle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirectoryMoveWaitsForReader(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "bundle"), filepath.Join(dir, "live")
	if err := os.Mkdir(from, 0700); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if err := renameDirectory(ctx, from, to); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected cancellation while directory was open, got %v", err)
	}
	time.AfterFunc(30*time.Millisecond, func() { reader.Close() })
	if err := renameDirectory(t.Context(), from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(to); err != nil {
		t.Fatal(err)
	}
}
