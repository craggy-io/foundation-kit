// Package driver registers the SQLite driver, so that only this adapter's internal
// packages name it.
package driver

import (
	"database/sql"
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Name is the database/sql driver name the import above registers.
const Name = "sqlite"

// Action is what a statement asks SQLite's authorizer for leave to do.
type Action int32

// The actions a policy passed to Authorize tells apart. Every other action has
// its own code, which a policy refuses by not naming it.
const (
	ActionSelect    = Action(sqlite.AuthSelect)
	ActionRead      = Action(sqlite.AuthRead)
	ActionFunction  = Action(sqlite.AuthFunction)
	ActionPragma    = Action(sqlite.AuthPragma)
	ActionRecursive = Action(sqlite.AuthRecursive)
)

// Limit names one of SQLite's per-connection limits.
type Limit int

// The limits SetLimit sets.
const (
	LimitLength        = Limit(sqlite3.SQLITE_LIMIT_LENGTH)
	LimitSQLLength     = Limit(sqlite3.SQLITE_LIMIT_SQL_LENGTH)
	LimitColumn        = Limit(sqlite3.SQLITE_LIMIT_COLUMN)
	LimitExprDepth     = Limit(sqlite3.SQLITE_LIMIT_EXPR_DEPTH)
	LimitCompound      = Limit(sqlite3.SQLITE_LIMIT_COMPOUND_SELECT)
	LimitVdbeOp        = Limit(sqlite3.SQLITE_LIMIT_VDBE_OP)
	LimitFunctionArg   = Limit(sqlite3.SQLITE_LIMIT_FUNCTION_ARG)
	LimitAttached      = Limit(sqlite3.SQLITE_LIMIT_ATTACHED)
	LimitLikePattern   = Limit(sqlite3.SQLITE_LIMIT_LIKE_PATTERN_LENGTH)
	LimitTriggerDepth  = Limit(sqlite3.SQLITE_LIMIT_TRIGGER_DEPTH)
	LimitWorkerThreads = Limit(sqlite3.SQLITE_LIMIT_WORKER_THREADS)
)

// Authorize makes allow decide every operation that statements compiled on
// conn's physical connection ask for, until that connection closes. arg1 and
// arg2 are SQLite's: the table and column for ActionRead, the function in arg2
// for ActionFunction, and the pragma and its new value for ActionPragma.
func Authorize(conn *sql.Conn, allow func(action Action, arg1, arg2 string) bool) error {
	return conn.Raw(func(dc any) error {
		r, ok := dc.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("sqlite: the driver has no authorizer")
		}
		return r.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, arg1, arg2, _, _ string) sqlite.AuthorizerReturnCode {
			if allow(Action(action), arg1, arg2) {
				return sqlite.AuthorizerOK
			}
			return sqlite.AuthorizerDeny
		})
	})
}

// SetLimit sets one limit on conn's physical connection and returns the value
// now in force, which SQLite may have lowered to the limit it was built with.
func SetLimit(conn *sql.Conn, limit Limit, value int) (int, error) {
	if _, err := sqlite.Limit(conn, int(limit), value); err != nil {
		return 0, err
	}
	return sqlite.Limit(conn, int(limit), -1)
}
