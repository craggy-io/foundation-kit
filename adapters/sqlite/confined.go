package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/craggy-io/foundation-kit/adapters/sqlite/internal/driver"
)

// Confinement bounds the queries of a Confined database. The zero value is the
// defaults.
type Confinement struct {
	// MaxValueBytes is the largest string, blob or row a query may read or
	// build. Zero means 16 MiB.
	MaxValueBytes int
	// MaxSQLBytes is the longest query text. Zero means 64 KiB.
	MaxSQLBytes int
	// Timeout is how long one query may run, rows read included, before SQLite
	// interrupts it. Zero means 5 seconds. A shorter deadline on the caller's
	// context still applies.
	Timeout time.Duration
	// BusyTimeout is how long a query waits for another connection's lock. Zero
	// means 5 seconds.
	BusyTimeout time.Duration
	// MaxOpenConns caps connections. Zero means 4.
	MaxOpenConns int
}

// The limits a Confinement doesn't expose. They are far above what a query
// written by hand needs and far below SQLite's defaults. Bound parameters keep
// SQLite's limit: full-text search binds them in its own statements, and Query
// passes none.
const (
	confinedColumns      = 500
	confinedExprDepth    = 200
	confinedCompound     = 50
	confinedVdbeOps      = 1_000_000
	confinedFunctionArgs = 100
	confinedLikePattern  = 1000
)

func (c Confinement) withDefaults() Confinement {
	if c.MaxValueBytes <= 0 {
		c.MaxValueBytes = 16 << 20
	}
	if c.MaxSQLBytes <= 0 {
		c.MaxSQLBytes = 64 << 10
	}
	if c.Timeout <= 0 {
		c.Timeout = 5 * time.Second
	}
	return c
}

// Confined is a database that runs SQL the program didn't write. SQLite itself
// holds each query to reading, so the caller needn't trust its own check of
// the query text. See OpenConfined.
type Confined struct {
	db     *sql.DB
	bounds Confinement
}

// OpenConfined opens the existing database at path for queries that come from
// outside the program, such as a person's or an agent's. path is a file path,
// not a URI.
//
// Whatever the query text says, a query on a Confined database can only read
// the database's own tables and views and call SQLite's built-in pure
// functions. SQLite refuses anything else when it compiles the statement:
//
//   - a write, a schema change, a transaction statement or VACUUM;
//   - ATTACH and DETACH, so no other file is opened or created;
//   - every PRAGMA and every pragma_* table, so no setting changes and the
//     database's path on the host stays hidden (reading data_version, a change
//     counter that full-text search needs, is the one exception);
//   - tables that expose SQLite's internals, such as sqlite_dbpage and dbstat;
//   - a function outside the allowed set, which leaves out load_extension;
//   - a value or query text over the Confinement's sizes, and a query that
//     runs past its Timeout.
//
// The file is opened read-only, in SQLite's defensive mode, and with
// trusted_schema off, so a view in the database can't reach what a query
// can't.
func OpenConfined(ctx context.Context, path string, bounds Confinement) (*Confined, error) {
	if path == ":memory:" {
		return nil, errors.New("sqlite: open confined: an in-memory database has nothing to read")
	}
	bounds = bounds.withDefaults()
	opts := Options{
		ReadOnly:     true,
		BusyTimeout:  bounds.BusyTimeout,
		MaxOpenConns: bounds.MaxOpenConns,
		Pragmas:      []string{"trusted_schema(0)"},
	}
	q := url.Values{}
	q.Set("_defensive", "1")
	db, err := openDSN(ctx, path, DSN(path, opts)+"&"+q.Encode(), opts)
	if err != nil {
		return nil, err
	}
	return &Confined{db: db, bounds: bounds}, nil
}

// Close closes the database. Queries still running fail.
func (c *Confined) Close() error { return c.db.Close() }

// Query runs one statement and calls read with its rows. read must not keep
// rows after it returns. Query's error is the statement's, read's, or the rows'
// own, such as the one that ends a query interrupted at its Timeout.
func (c *Confined) Query(ctx context.Context, query string, read func(*sql.Rows) error) error {
	ctx, cancel := context.WithTimeout(ctx, c.bounds.Timeout)
	defer cancel()
	conn, err := c.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("sqlite: confined query: %w", err)
	}
	defer conn.Close()
	// The pool may hand out a connection it opened a moment ago, so confine
	// whichever one this is before it sees the query.
	if err := c.bounds.confine(conn); err != nil {
		return fmt.Errorf("sqlite: confine connection: %w", err)
	}
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	return errors.Join(read(rows), rows.Err(), rows.Close())
}

func (c Confinement) confine(conn *sql.Conn) error {
	for _, l := range []struct {
		limit driver.Limit
		value int
	}{
		{driver.LimitLength, c.MaxValueBytes},
		{driver.LimitSQLLength, c.MaxSQLBytes},
		{driver.LimitColumn, confinedColumns},
		{driver.LimitExprDepth, confinedExprDepth},
		{driver.LimitCompound, confinedCompound},
		{driver.LimitVdbeOp, confinedVdbeOps},
		{driver.LimitFunctionArg, confinedFunctionArgs},
		{driver.LimitLikePattern, confinedLikePattern},
		{driver.LimitAttached, 0},
		{driver.LimitTriggerDepth, 0},
		{driver.LimitWorkerThreads, 0},
	} {
		got, err := driver.SetLimit(conn, l.limit, l.value)
		if err != nil {
			return err
		}
		if got > l.value {
			return fmt.Errorf("limit %d is %d, not %d", l.limit, got, l.value)
		}
	}
	return driver.Authorize(conn, confinedAllows)
}

// confinedAllows is the authorizer of a Confined database: it names what a
// query may do, and SQLite refuses every other action.
func confinedAllows(action driver.Action, arg1, arg2 string) bool {
	switch action {
	case driver.ActionSelect, driver.ActionRecursive:
		return true
	case driver.ActionRead:
		return confinedReads(strings.ToLower(arg1))
	case driver.ActionFunction:
		return confinedFunctions[strings.ToLower(arg2)]
	case driver.ActionPragma:
		// Full-text search reads this change counter before each query. It
		// takes no value and tells a query nothing about the host.
		return strings.EqualFold(arg1, "data_version") && arg2 == ""
	}
	return false
}

// confinedReads reports whether a query may read table. SQLite's own tables
// are refused apart from the schema and the statistics: the rest show raw
// pages, settings or host paths.
func confinedReads(table string) bool {
	switch table {
	case "sqlite_master", "sqlite_schema", "sqlite_temp_master", "sqlite_temp_schema",
		"sqlite_sequence", "sqlite_stat1", "sqlite_stat4":
		return true
	case "dbstat", "bytecode", "tables_used":
		return false
	}
	return !strings.HasPrefix(table, "sqlite_") && !strings.HasPrefix(table, "pragma_")
}

// confinedFunctions is every function a confined query may call: SQLite's
// built-in functions that only compute from their arguments or the clock. A
// test compares it with what the driver offers, so a driver upgrade that adds
// a function fails until someone places it here or in that test's refusals.
var confinedFunctions = set(
	// Scalars.
	"abs", "char", "coalesce", "concat", "concat_ws", "format", "glob", "hex", "if", "ifnull", "iif",
	"instr", "length", "like", "likelihood", "likely", "lower", "ltrim", "max", "min", "nullif",
	"octet_length", "printf", "quote", "random", "randomblob", "replace", "round", "rtrim", "sign",
	"soundex", "sqlite_version", "substr", "substring", "subtype", "trim", "typeof", "unhex", "unicode",
	"unistr", "unistr_quote", "unlikely", "upper", "zeroblob",
	// Maths.
	"acos", "acosh", "asin", "asinh", "atan", "atan2", "atanh", "ceil", "ceiling", "cos", "cosh",
	"degrees", "exp", "floor", "ln", "log", "log10", "log2", "mod", "pi", "pow", "power", "radians",
	"sin", "sinh", "sqrt", "tan", "tanh", "trunc",
	// Dates and times.
	"current_date", "current_time", "current_timestamp", "date", "datetime", "julianday", "strftime",
	"time", "timediff", "unixepoch",
	// Aggregates and window functions.
	"avg", "count", "cume_dist", "dense_rank", "first_value", "group_concat", "lag", "last_value",
	"lead", "nth_value", "ntile", "percent_rank", "rank", "row_number", "string_agg", "sum", "total",
	// JSON.
	"->", "->>", "json", "json_array", "json_array_insert", "json_array_length", "json_error_position",
	"json_extract", "json_group_array", "json_group_object", "json_insert", "json_object", "json_patch",
	"json_pretty", "json_quote", "json_remove", "json_replace", "json_set", "json_type", "json_valid",
	"jsonb", "jsonb_array", "jsonb_array_insert", "jsonb_extract", "jsonb_group_array",
	"jsonb_group_object", "jsonb_insert", "jsonb_object", "jsonb_patch", "jsonb_remove",
	"jsonb_replace", "jsonb_set",
	// Full-text search over a table the database already has.
	"bm25", "highlight", "match", "snippet",
)

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}
