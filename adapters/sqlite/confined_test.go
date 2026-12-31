package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// confinedFixture makes a database with a table, a view and a full-text table,
// and opens it confined.
func confinedFixture(t *testing.T, bounds Confinement) (*Confined, string) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "notes.db")
	w, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL, attrs TEXT NOT NULL DEFAULT '{}')`,
		`INSERT INTO notes (body, attrs) VALUES ('first note', '{"k":1}'), ('second note', '{"k":2}')`,
		`CREATE VIEW bodies AS SELECT body FROM notes`,
		`CREATE VIRTUAL TABLE notes_fts USING fts5(body)`,
		`INSERT INTO notes_fts (body) SELECT body FROM notes`,
	} {
		if _, err := w.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := OpenConfined(ctx, path, bounds)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, path
}

// count runs query and returns how many rows it gave.
func count(ctx context.Context, c *Confined, query string) (int, error) {
	n := 0
	err := c.Query(ctx, query, func(rows *sql.Rows) error {
		for rows.Next() {
			n++
		}
		return nil
	})
	return n, err
}

func TestConfinedRunsOrdinaryQueries(t *testing.T) {
	c, _ := confinedFixture(t, Confinement{})
	for query, want := range map[string]int{
		`SELECT id, body FROM notes ORDER BY id`: 2,
		`SELECT body FROM bodies`:                2,
		`SELECT "body" AS [b], upper(body), length(body) FROM notes WHERE body LIKE 'f%'`:                                 1,
		`SELECT json_extract(attrs, '$.k'), attrs ->> 'k' FROM notes`:                                                     2,
		`SELECT j.value FROM notes, json_each('[1,2,3]') AS j`:                                                            6,
		`SELECT count(*) OVER (), row_number() OVER (ORDER BY id) FROM notes`:                                             2,
		`SELECT strftime('%Y', 'now'), printf('%05d', id), hex(zeroblob(4)) FROM notes`:                                   2,
		`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x < 10) SELECT x FROM n`:                      10,
		`SELECT name FROM sqlite_master WHERE type = 'view'`:                                                              1,
		`EXPLAIN QUERY PLAN SELECT body FROM notes WHERE id = 1`:                                                          1,
		`SELECT highlight(notes_fts, 0, '<', '>') FROM notes_fts WHERE notes_fts MATCH 'second' ORDER BY bm25(notes_fts)`: 1,
		`SELECT body FROM notes UNION SELECT body FROM bodies;`:                                                           2,
	} {
		got, err := count(t.Context(), c, query)
		if err != nil || got != want {
			t.Errorf("%s: %d rows, %v; want %d", query, got, err, want)
		}
	}
}

func TestConfinedRefusesEverythingButReading(t *testing.T) {
	c, path := confinedFixture(t, Confinement{})
	dir := filepath.Dir(path)
	other := filepath.Join(dir, "other.db")
	for _, query := range []string{
		`INSERT INTO notes (body) VALUES ('x')`,
		`UPDATE notes SET body = 'x'`,
		`DELETE FROM notes`,
		`REPLACE INTO notes (id, body) VALUES (1, 'x')`,
		`CREATE TABLE t (a)`,
		`CREATE TEMP TABLE t (a)`,
		`CREATE VIEW v AS SELECT 1`,
		`CREATE TEMP TRIGGER tr AFTER INSERT ON notes BEGIN SELECT 1; END`,
		`DROP TABLE notes`,
		`ALTER TABLE notes ADD COLUMN c`,
		`REINDEX`,
		`ANALYZE`,
		`VACUUM`,
		`VACUUM INTO '` + other + `'`,
		`ATTACH '` + other + `' AS o`,
		`ATTACH ':memory:' AS m`,
		`DETACH main`,
		`BEGIN`,
		`SAVEPOINT s`,
		`PRAGMA query_only = 0`,
		`PRAGMA database_list`,
		`PRAGMA data_version = 5`,
		`PRAGMA writable_schema = 1`,
		`PRAGMA trusted_schema = 1`,
		`SELECT file FROM pragma_database_list`,
		`SELECT * FROM "pragma_database_list"`,
		`SELECT * FROM 'pragma_compile_options'`,
		`SELECT name FROM pragma_function_list`,
		`SELECT * FROM sqlite_dbpage`,
		`SELECT * FROM dbstat`,
		`SELECT load_extension('x')`,
		`SELECT "load_extension"('x')`,
		`SELECT sqlite_compileoption_get(0)`,
		`SELECT sqlite_source_id()`,
		`SELECT fts5_source_id()`,
		`SELECT body FROM notes WHERE id = ?`,
		`SELECT 1; DELETE FROM notes`,
		`EXPLAIN DELETE FROM notes`,
	} {
		if n, err := count(t.Context(), c, query); err == nil {
			t.Errorf("%s: ran and gave %d rows", query, n)
		}
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused query made %s: %v", other, err)
	}
	// A refusal changed nothing, and didn't lift a setting for the next query on
	// the same connection.
	if n, err := count(t.Context(), c, `SELECT id FROM notes`); err != nil || n != 2 {
		t.Fatalf("after the refusals: %d rows, %v", n, err)
	}
	if n, err := count(t.Context(), c, `DELETE FROM notes`); err == nil {
		t.Fatalf("a write ran after the refusals and gave %d rows", n)
	}
}

func TestConfinedBoundsValuesAndQueryText(t *testing.T) {
	c, _ := confinedFixture(t, Confinement{MaxValueBytes: 1 << 20, MaxSQLBytes: 1 << 10})
	for _, query := range []string{
		`SELECT zeroblob(1000000000)`,
		`SELECT length(zeroblob(2000000))`,
		`SELECT printf('%1000000000d', 1)`,
		`SELECT printf('%.*c', 2000000, 'x')`,
		`SELECT replace(printf('%.*c', 1000000, 'x'), 'x', 'xxxxxxxxxxxxxxxx')`,
		`SELECT hex(randomblob(900000))`,
		`SELECT group_concat(printf('%.*c', 600000, 'x')) FROM notes`,
		`SELECT '` + strings.Repeat("a", 2<<10) + `'`,
		`SELECT ` + strings.Repeat("-(", 300) + "1" + strings.Repeat(")", 300),
		`SELECT 1` + strings.Repeat(" UNION ALL SELECT 1", 60),
	} {
		if n, err := count(t.Context(), c, query); err == nil {
			t.Errorf("%.60s: ran and gave %d rows", query, n)
		}
	}
	if n, err := count(t.Context(), c, `SELECT length(zeroblob(500000)), printf('%.*c', 1000, 'x')`); err != nil || n != 1 {
		t.Fatalf("a value inside the limit: %d rows, %v", n, err)
	}
}

func TestConfinedInterruptsARunawayQuery(t *testing.T) {
	c, _ := confinedFixture(t, Confinement{Timeout: 200 * time.Millisecond})
	for name, query := range map[string]string{
		"no rows until the end": `WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n) SELECT count(*) FROM n`,
		"rows without end":      `WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n) SELECT x FROM n`,
	} {
		start := time.Now()
		n, err := count(t.Context(), c, query)
		if err == nil {
			t.Errorf("%s: finished with %d rows", name, n)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s: stopped after %v", name, took)
		}
	}
	// The connection is usable again, and the caller's own deadline counts too.
	if n, err := count(t.Context(), c, `SELECT id FROM notes`); err != nil || n != 2 {
		t.Fatalf("after an interrupted query: %d rows, %v", n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := count(ctx, c, `SELECT id FROM notes`); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled caller: %v", err)
	}
}

// A view can't be a way round the authorizer: what it does is checked like the
// query that reads it.
func TestConfinedChecksWhatAViewDoes(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hostile.db")
	w, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE notes (body TEXT)`,
		`CREATE VIEW paths AS SELECT file FROM pragma_database_list`,
		`CREATE VIEW big AS SELECT zeroblob(1000000000) AS b`,
	} {
		if _, err := w.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := OpenConfined(ctx, path, Confinement{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, query := range []string{`SELECT * FROM paths`, `SELECT length(b) FROM big`} {
		if n, err := count(ctx, c, query); err == nil {
			t.Errorf("%s: ran and gave %d rows", query, n)
		}
	}
}

// Every connection of the pool is confined, not only the first.
func TestConfinedHoldsOnEveryConnection(t *testing.T) {
	c, _ := confinedFixture(t, Confinement{MaxOpenConns: 3})
	ctx := t.Context()
	var held []*sql.Conn
	for range 2 {
		conn, err := c.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
	}
	// With two connections taken, this query gets a third, new one.
	if n, err := count(ctx, c, `PRAGMA database_list`); err == nil {
		t.Errorf("a new connection ran a PRAGMA and gave %d rows", n)
	}
	for _, conn := range held {
		_ = conn.Close()
	}
	for range 6 {
		if n, err := count(ctx, c, `SELECT zeroblob(1000000000)`); err == nil {
			t.Errorf("a pooled connection built a huge value: %d rows", n)
		}
	}
}

func TestOpenConfinedNeedsAnExistingFile(t *testing.T) {
	if _, err := OpenConfined(t.Context(), filepath.Join(t.TempDir(), "absent.db"), Confinement{}); err == nil {
		t.Error("opened a database that isn't there")
	}
	if _, err := OpenConfined(t.Context(), ":memory:", Confinement{}); err == nil {
		t.Error("opened an in-memory database")
	}
}

// The driver's functions are each either allowed or named here as refused, so
// an upgrade that adds one can't widen what a confined query may call unseen.
func TestConfinedPlacesEveryDriverFunction(t *testing.T) {
	refused := set(
		"load_extension", "sqlite_log", "sqlite_offset", "sqlite_compileoption_get",
		"sqlite_compileoption_used", "sqlite_source_id",
		// A query can't write, so these only report on the connection.
		"changes", "last_insert_rowid", "total_changes",
		// Extensions the adapter's users have no tables for.
		"fts5", "fts5_get_locale", "fts5_insttoken", "fts5_locale", "fts5_source_id",
		"geopoly_area", "geopoly_bbox", "geopoly_blob", "geopoly_ccw", "geopoly_contains_point",
		"geopoly_debug", "geopoly_group_bbox", "geopoly_json", "geopoly_overlap", "geopoly_regular",
		"geopoly_svg", "geopoly_within", "geopoly_xform", "rtreecheck", "rtreedepth", "rtreenode",
	)
	db, err := Open(t.Context(), ":memory:", Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), `SELECT DISTINCT name FROM pragma_function_list`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var offered []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		offered = append(offered, name)
		switch {
		case confinedFunctions[name] && refused[name]:
			t.Errorf("%s is both allowed and refused", name)
		case !confinedFunctions[name] && !refused[name]:
			t.Errorf("the driver offers %s, which is neither allowed nor refused", name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for name := range confinedFunctions {
		if !slices.Contains(offered, name) {
			t.Errorf("%s is allowed but the driver doesn't offer it", name)
		}
	}
}
