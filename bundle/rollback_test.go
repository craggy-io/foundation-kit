package bundle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFailedRollbackKeepsPreviousVersion(t *testing.T) {
	dir := t.TempDir()
	stage := filepath.Join(dir, ".install")
	m := move{stage: stage, previous: filepath.Join(stage, "previous"), final: filepath.Join(dir, "missing", "live")}
	if err := os.MkdirAll(m.previous, 0700); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("validation failed")
	err := m.rollback(cause)
	m.cleanup()
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), m.previous) {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.previous); err != nil {
		t.Fatal(err)
	}
}
