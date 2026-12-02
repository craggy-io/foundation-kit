# Structured events

`Envelope` contains id, versioned type, source, scope, subject, time, causation, tracks and object data. Call `Validate` before publication. Producers choose stable IDs; hosts supply trusted source and scope. Hosts stamp tracks from the authenticated caller in the same scope so admitted work retains accounting provenance across restarts. Consumers must not treat payload values as authority.

## Implementation status

- Implemented: structural validation and JSON envelope.
- Producer schema validation is host-owned.
