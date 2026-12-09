package psql

import "strings"

// select for update

type ForUpdateClause struct {
	left Expr
	// the aliases to lock, every table in the from clause when empty
	of []string
	// leave out rows another transaction has locked instead of waiting for them
	skipLocked bool
}

func (s ForUpdateClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" for update ")
	if len(s.of) > 0 {
		r.B.WriteString("of " + strings.Join(s.of, ", ") + " ")
	}
	if s.skipLocked {
		r.B.WriteString("skip locked ")
	}
}

// SkipLocked leaves out rows another transaction has locked instead of waiting for them: a queue's claim takes the
// next free row
func (s ForUpdateClause) SkipLocked() ForUpdateClause {
	s.skipLocked = true
	return s
}

func (s WhereClause) ForUpdate() ForUpdateClause {
	return ForUpdateClause{left: s}
}

// ForUpdateOf locks only the named aliases' rows, so a join can read other tables without locking them
func (s OrderByClause) ForUpdateOf(aliases ...string) ForUpdateClause {
	return ForUpdateClause{left: s, of: aliases}
}

// ForShareOf also share locks the named aliases' rows: "for update of a for share of b". Postgres locks a returned
// row's tables in the order the clauses name them, so the update ones come first.
func (s ForUpdateClause) ForShareOf(aliases ...string) ForShareClause {
	return ForShareClause{left: s, of: aliases}
}

func (s LimitClause) ForUpdate() ForUpdateClause {
	return ForUpdateClause{left: s}
}

func (s LimitClause) ForUpdateOf(aliases ...string) ForUpdateClause {
	return ForUpdateClause{left: s, of: aliases}
}

func (s OrderByClause) ForUpdate() ForUpdateClause {
	return ForUpdateClause{left: s}
}

// select for no key update
//
// FOR NO KEY UPDATE is what postgres takes for an update that leaves the row's keys alone. Holders wait on each
// other, but not on FOR KEY SHARE, so it serializes writers on a row that foreign keys keep pointing at without
// waiting for (or deadlocking with) every transaction that inserted a reference to it, see ForKeyShare.

type ForNoKeyUpdateClause struct {
	left Expr
	// the aliases to lock, every table in the from clause when empty
	of []string
}

func (s ForNoKeyUpdateClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" for no key update ")
	if len(s.of) > 0 {
		r.B.WriteString("of " + strings.Join(s.of, ", ") + " ")
	}
}

func (s WhereClause) ForNoKeyUpdate() ForNoKeyUpdateClause {
	return ForNoKeyUpdateClause{left: s}
}

func (s LimitClause) ForNoKeyUpdate() ForNoKeyUpdateClause {
	return ForNoKeyUpdateClause{left: s}
}

func (s OrderByClause) ForNoKeyUpdate() ForNoKeyUpdateClause {
	return ForNoKeyUpdateClause{left: s}
}

// ForUpdateOf also locks the named aliases' rows for update: "for no key update of a for update of b", in that order
func (s ForNoKeyUpdateClause) ForUpdateOf(aliases ...string) ForUpdateClause {
	return ForUpdateClause{left: s, of: aliases}
}

// ForKeyShareOf also key share locks the named aliases' rows: "for no key update of a for key share of b", in that order
func (s ForNoKeyUpdateClause) ForKeyShareOf(aliases ...string) ForKeyShareClause {
	return ForKeyShareClause{left: s, of: aliases}
}

// select for key share
//
// FOR KEY SHARE is the weakest row lock postgres has, the same one it takes implicitly on a referenced row
// whenever a foreign key is inserted or updated. Any number of transactions can hold it on the same row at
// once, so holders never wait on each other. It only conflicts with FOR UPDATE (and deletes or key changes),
// so a transaction that wants FOR UPDATE waits until every current holder commits or rolls back.
//
// Under read committed a locking select that had to wait re-reads the newest committed version of the row,
// so whatever it returns is current as of taking the lock, and it stays that way until this transaction ends.
//
// Caveat: a new FOR KEY SHARE request does not queue behind a waiting FOR UPDATE, it is granted immediately
// while the current holders are compatible. A constant stream of overlapping holders could delay FOR UPDATE.
// Keep transactions that take it short.
//
// Postgres docs: https://www.postgresql.org/docs/current/explicit-locking.html#LOCKING-ROWS

type ForKeyShareClause struct {
	left Expr
	// the aliases to lock, every table in the from clause when empty
	of []string
}

func (s ForKeyShareClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" for key share ")
	if len(s.of) > 0 {
		r.B.WriteString("of " + strings.Join(s.of, ", ") + " ")
	}
}

// ForKeyShareOf locks only the named aliases' rows, so a join can read other tables without locking them
func (s OrderByClause) ForKeyShareOf(aliases ...string) ForKeyShareClause {
	return ForKeyShareClause{left: s, of: aliases}
}

// ForUpdateOf also locks the named aliases' rows for update: "for key share of a for update of b". Postgres locks a
// returned row's tables in the order the clauses name them, so the key share ones come first.
func (s ForKeyShareClause) ForUpdateOf(aliases ...string) ForUpdateClause {
	return ForUpdateClause{left: s, of: aliases}
}

// ForNoKeyUpdateOf also locks the named aliases' rows for no key update: "for key share of a for no key update of b",
// in that order
func (s ForKeyShareClause) ForNoKeyUpdateOf(aliases ...string) ForNoKeyUpdateClause {
	return ForNoKeyUpdateClause{left: s, of: aliases}
}

func (s WhereClause) ForKeyShare() ForKeyShareClause {
	return ForKeyShareClause{left: s}
}

func (s LimitClause) ForKeyShare() ForKeyShareClause {
	return ForKeyShareClause{left: s}
}

func (s OrderByClause) ForKeyShare() ForKeyShareClause {
	return ForKeyShareClause{left: s}
}

// select for share
//
// FOR SHARE blocks every update of the row, not just key changes, so a check on a mutable column (like a user's
// active flag) holds until this transaction ends. Holders don't wait on each other. Under read committed a select
// that had to wait re-evaluates its where clause against the newest committed row, so a row that stopped matching
// while it waited is left out.

type ForShareClause struct {
	left Expr
	// the aliases to lock, every table in the from clause when empty
	of []string
}

func (s ForShareClause) SQL(r *RenderCtx) {
	s.left.SQL(r)
	r.B.WriteString(" for share ")
	if len(s.of) > 0 {
		r.B.WriteString("of " + strings.Join(s.of, ", ") + " ")
	}
}

func (s WhereClause) ForShare() ForShareClause {
	return ForShareClause{left: s}
}

func (s LimitClause) ForShare() ForShareClause {
	return ForShareClause{left: s}
}

func (s OrderByClause) ForShare() ForShareClause {
	return ForShareClause{left: s}
}

// ForShareOf share locks only the named aliases' rows, so a join can read other tables without locking them
func (s OrderByClause) ForShareOf(aliases ...string) ForShareClause {
	return ForShareClause{left: s, of: aliases}
}

// ForKeyShareOf also key share locks the named aliases' rows: "for share of a for key share of b", in that order
func (s ForShareClause) ForKeyShareOf(aliases ...string) ForKeyShareClause {
	return ForKeyShareClause{left: s, of: aliases}
}

// ForUpdateOf also locks the named aliases' rows for update: "for share of a for update of b", in that order
func (s ForShareClause) ForUpdateOf(aliases ...string) ForUpdateClause {
	return ForUpdateClause{left: s, of: aliases}
}
