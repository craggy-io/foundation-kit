// Package event defines Envelope, a versioned immutable fact exchanged between
// producers and hosts. Validate checks its structural contract without I/O.
// Hosts establish source, scope, causation and tracks; payloads cannot grant
// authority. Callers must not mutate Data, Causation or Tracks while sharing an
// envelope.
package event
