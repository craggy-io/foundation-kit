package bundle

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// A short-lived reader of the new files can block moving a directory.
// Match the bounded delay used for fsx replacements. Retry only the failed
// rename, so a published move, validation and subscribers never run twice.
func renameDirectory(ctx context.Context, from, to string) error {
	const sharingViolation = syscall.Errno(32)
	for wait := 10 * time.Millisecond; ; wait *= 2 {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := os.Rename(from, to)
		if wait > time.Second || !(errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, sharingViolation)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}
