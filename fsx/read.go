package fsx

// ReadFile reads a file that WriteFile or Write replaces. On Windows a reader
// that opens the file while it is being replaced is refused with access denied
// or a sharing violation; ReadFile retries those for up to about two seconds,
// as the replace itself does, so a reader never fails for having read at the
// moment a writer published.
func ReadFile(path string) ([]byte, error) { return readFile(path) }
