package database

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	dbpkg "github.com/uwaserver/uwas/internal/database"
)

// runExplorerSQL is the client call behind the write console (test seam).
var runExplorerSQL = func(sql string) (string, error) { return dbpkg.RunExplorerSQL(sql, false) }

// rowCountMarker tags the ROW_COUNT() line appended after the statement, so the
// affected-row count can be told apart from rows the statement itself printed
// (OPTIMIZE, CHECK and RETURNING produce result sets).
const rowCountMarker = "__uwas_row_count__"

// writeEngines are the storage engines CREATE/ALTER TABLE may name. CONNECT,
// FEDERATED and friends read files or remote servers as the database server.
var writeEngines = map[string]bool{"INNODB": true, "MYISAM": true, "ARIA": true, "MEMORY": true, "HEAP": true}

// writeForbidden are words that reach outside the database being edited: the
// server's file system (OUTFILE, DUMPFILE, LOAD_FILE, INFILE, DATA/INDEX
// DIRECTORY), other servers (CONNECTION) or another account's privileges
// (DEFINER).
var writeForbidden = map[string]bool{
	"OUTFILE": true, "DUMPFILE": true, "LOAD_FILE": true, "INFILE": true,
	"DIRECTORY": true, "CONNECTION": true, "DEFINER": true,
}

// checkWriteStatement accepts one data or table statement for the write
// console and returns its scan. It refuses anything that is not a row change
// or a table/index operation (users, grants, SET, USE, databases, routines,
// triggers, events, views), and anything listed in writeForbidden.
func checkWriteStatement(sql string) (*sqlScan, string, error) {
	// Where a string literal ends depends on the server's sql_mode: under
	// NO_BACKSLASH_ESCAPES a backslash is a literal character, so 'a\' closes
	// where the scanner sees an escaped quote, and the database check below
	// would be reading a different statement from the one the server runs.
	if strings.IndexByte(sql, '\\') >= 0 {
		return nil, "", errors.New("backslashes are not allowed in write statements (their meaning depends on the server's sql_mode); write a quote as '' and use CHAR(10) for a newline")
	}
	sc, err := scanSQL(sql)
	if err != nil {
		return nil, "", err
	}
	if sc.hasComment {
		return nil, "", errors.New("comments are not allowed in write statements")
	}
	w := sc.upperWords()
	if len(w) == 0 {
		return nil, "", errors.New("sql required")
	}
	at := func(i int) string {
		if i < len(w) {
			return w[i]
		}
		return ""
	}
	kind := ""
	switch at(0) {
	case "INSERT", "REPLACE", "UPDATE", "DELETE":
		kind = at(0)
	case "TRUNCATE":
		kind = "TRUNCATE"
	case "CREATE":
		switch {
		case at(1) == "TABLE", at(1) == "TEMPORARY" && at(2) == "TABLE",
			at(1) == "OR" && at(2) == "REPLACE" && at(3) == "TABLE",
			at(1) == "INDEX",
			(at(1) == "UNIQUE" || at(1) == "FULLTEXT" || at(1) == "SPATIAL") && at(2) == "INDEX":
			kind = "CREATE"
		}
	case "ALTER":
		if at(1) == "TABLE" || ((at(1) == "ONLINE" || at(1) == "IGNORE") && at(2) == "TABLE") {
			kind = "ALTER TABLE"
		}
	case "DROP":
		if at(1) == "TABLE" || at(1) == "INDEX" || (at(1) == "TEMPORARY" && at(2) == "TABLE") {
			kind = "DROP"
		}
	case "RENAME":
		if at(1) == "TABLE" {
			kind = "RENAME TABLE"
		}
	case "OPTIMIZE", "REPAIR", "ANALYZE", "CHECK":
		if at(1) == "TABLE" || ((at(1) == "LOCAL" || at(1) == "NO_WRITE_TO_BINLOG") && at(2) == "TABLE") {
			kind = at(0) + " TABLE"
		}
	}
	if kind == "" {
		return nil, "", errors.New("only INSERT, UPDATE, DELETE, REPLACE, TRUNCATE, CREATE/ALTER/DROP/RENAME TABLE, CREATE/DROP INDEX and OPTIMIZE/REPAIR/ANALYZE/CHECK TABLE are allowed here; run SELECT in the query console")
	}
	for _, word := range w {
		if writeForbidden[word] {
			return nil, "", fmt.Errorf("%s is not allowed in write statements", word)
		}
	}
	// MySQL/MariaDB allows calling built-in functions with backticks
	// (e.g. `LOAD_FILE`('/etc/shadow')), which scanSQL emits as tokIdent (F72702).
	for _, t := range sc.toks {
		if t.kind == tokIdent && strings.EqualFold(t.text, "LOAD_FILE") {
			return nil, "", errors.New("LOAD_FILE is not allowed in write statements")
		}
	}
	for i, t := range sc.toks {
		if t.kind != tokWord || !strings.EqualFold(t.text, "ENGINE") {
			continue
		}
		j := i + 1
		if j < len(sc.toks) && sc.toks[j].kind == tokPunct && sc.toks[j].text == "=" {
			j++
		}
		eng := ""
		if j < len(sc.toks) {
			eng = strings.Trim(sc.toks[j].text, `'"`)
		}
		if !writeEngines[strings.ToUpper(eng)] {
			return nil, "", fmt.Errorf("storage engine %q is not allowed (InnoDB, MyISAM, Aria, MEMORY)", eng)
		}
	}
	return sc, kind, nil
}

// crossDatabaseRef returns the first "name.something" qualifier in the
// statement that names a database other than db (any database on the server,
// or a system schema). An alias spelled like a database name is refused too:
// the console cannot tell them apart without parsing the statement.
func crossDatabaseRef(sc *sqlScan, db string, databases []string) string {
	known := map[string]bool{"mysql": true, "information_schema": true, "performance_schema": true, "sys": true}
	for _, d := range databases {
		known[strings.ToLower(d)] = true
	}
	for i := 0; i+2 < len(sc.toks); i++ {
		t := sc.toks[i]
		if sc.toks[i+1].kind != tokPunct || sc.toks[i+1].text != "." {
			continue
		}
		switch {
		case t.kind == tokWord || t.kind == tokIdent:
		case t.kind == tokString && strings.HasPrefix(t.text, `"`):
			// Under ANSI_QUOTES "name" is an identifier: "mysql"."user".
			t.text = strings.ReplaceAll(strings.Trim(t.text, `"`), `""`, `"`)
		default:
			continue
		}
		if i > 0 && sc.toks[i-1].kind == tokPunct && sc.toks[i-1].text == "." {
			continue // the middle of a.b.c: only the leftmost part can be a database
		}
		if t.text == db {
			continue
		}
		if known[strings.ToLower(t.text)] {
			return t.text
		}
	}
	return ""
}

// clientError picks the server's message (e.g. "ERROR 1146 (42S02) at line 2:
// Table 'shop.x' doesn't exist") out of the client's combined output.
func clientError(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, "ERROR "); i >= 0 {
		msg = msg[i:]
		if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
			msg = msg[:nl]
		}
		return strings.TrimSpace(msg)
	}
	return "statement failed"
}

// ExploreExecute runs one write statement against one database (#183): row
// changes and table maintenance from the panel instead of a .sql upload. The
// client connects as the database administrator, so this asks for the PIN like
// Import and Drop, stays inside the named database, refuses system schemas and
// file/remote access, and records every attempt in the audit log.
func (h *Handler) ExploreExecute(w http.ResponseWriter, r *http.Request) {
	if !h.deps.RequireAdmin(w, r) || !h.deps.RequirePin(w, r) {
		return
	}
	db := r.PathValue("db")
	if !dbpkg.ValidDBIdentifier(db) {
		jsonError(w, "invalid database name", http.StatusBadRequest)
		return
	}
	if msg := systemDBTarget(db); msg != "" {
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req struct {
		SQL string `json:"sql"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	audit := func(detail string, ok bool) {
		stmt := req.SQL
		if len(stmt) > 200 {
			stmt = stmt[:200] + "…"
		}
		h.deps.RecordAudit(r, "database.explore_write", db+": "+detail+": "+stmt, ok)
	}
	sc, kind, err := checkWriteStatement(req.SQL)
	if err != nil {
		audit(err.Error(), false)
		jsonError(w, err.Error(), http.StatusForbidden)
		return
	}
	dbsOut, err := runExplorerSQL("SHOW DATABASES")
	if err != nil {
		h.deps.LogError("db explorer: list databases failed", "error", err)
		jsonError(w, "cannot list databases to check the statement", http.StatusInternalServerError)
		return
	}
	if other := crossDatabaseRef(sc, db, strings.Fields(dbsOut)); other != "" {
		msg := fmt.Sprintf("the statement refers to %q, which is another database; only %q can be changed here (rename a table alias that matches a database name)", other, db)
		audit(msg, false)
		jsonError(w, msg, http.StatusForbidden)
		return
	}

	full := fmt.Sprintf("USE %s;\n%s;\nSELECT '%s', ROW_COUNT();\n", dbpkg.BacktickID(db), sc.oneLine, rowCountMarker)
	out, err := runExplorerSQL(full)
	if err != nil {
		msg := clientError(err)
		h.deps.LogError("db explorer write failed", "db", db, "error", err)
		audit(msg, false)
		jsonError(w, msg, http.StatusBadRequest)
		return
	}
	affected := int64(-1)
	rows := [][]string{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(line, rowCountMarker+"\t") {
			if n, perr := strconv.ParseInt(strings.TrimPrefix(line, rowCountMarker+"\t"), 10, 64); perr == nil {
				affected = n
			}
			continue
		}
		if line != "" && len(rows) < 500 {
			rows = append(rows, strings.Split(line, "\t"))
		}
	}
	audit(kind+", affected "+strconv.FormatInt(affected, 10), true)
	jsonResponse(w, map[string]any{
		"statement": kind,
		"affected":  affected,
		"rows":      rows,
	})
}
