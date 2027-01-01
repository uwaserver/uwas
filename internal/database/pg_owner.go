package database

import (
	"fmt"
	"regexp"
	"strings"
)

// pgTakeOwnershipSQL makes the owner of the current database the owner of what
// an import left to somebody else's account: a superuser, who runs the import
// and owns what a dump made with --no-owner creates, or the owner of the
// database the dump was made from. The import answered "done", and the
// database's own user got "permission denied" for every table. Objects of other
// roles stay theirs, and so do those of extensions.
const pgTakeOwnershipSQL = `DO $uwas$
DECLARE
  me oid; me_name name; cmd text;
BEGIN
  SET LOCAL search_path = pg_catalog;
  SELECT r.oid, r.rolname INTO me, me_name FROM pg_database d JOIN pg_roles r ON r.oid = d.datdba
    WHERE d.datname = current_database() AND NOT r.rolsuper;
  IF me IS NULL THEN RETURN; END IF;
  FOR cmd IN
    WITH foreigner AS (
      SELECT oid FROM pg_roles WHERE oid <> me AND (rolsuper OR oid IN (SELECT datdba FROM pg_database))
    ), ns AS (
      SELECT * FROM pg_namespace n WHERE nspname !~ '^pg_' AND nspname <> 'information_schema'
        AND NOT EXISTS (SELECT 1 FROM pg_depend WHERE classid = 'pg_namespace'::regclass AND objid = n.oid AND deptype = 'e')
    )
    SELECT format('ALTER SCHEMA %I OWNER TO %I', nspname, me_name) FROM ns WHERE nspowner IN (SELECT oid FROM foreigner)
    UNION ALL
    SELECT format('ALTER %s %I.%I OWNER TO %I',
        CASE c.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'S' THEN 'SEQUENCE'
          WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'c' THEN 'TYPE' ELSE 'TABLE' END, ns.nspname, c.relname, me_name)
      FROM pg_class c JOIN ns ON ns.oid = c.relnamespace
      WHERE c.relkind IN ('r','p','v','m','f','S','c') AND c.relowner IN (SELECT oid FROM foreigner)
        AND NOT EXISTS (SELECT 1 FROM pg_depend WHERE classid = 'pg_class'::regclass AND objid = c.oid
          AND (deptype = 'e' OR c.relkind = 'S' AND deptype IN ('a','i')))
    UNION ALL
    SELECT format('ALTER %s %s OWNER TO %I', CASE p.prokind WHEN 'p' THEN 'PROCEDURE' WHEN 'a' THEN 'AGGREGATE' ELSE 'FUNCTION' END,
        p.oid::regprocedure, me_name)
      FROM pg_proc p JOIN ns ON ns.oid = p.pronamespace
      WHERE p.proowner IN (SELECT oid FROM foreigner)
        AND NOT EXISTS (SELECT 1 FROM pg_depend WHERE classid = 'pg_proc'::regclass AND objid = p.oid AND deptype = 'e')
    UNION ALL
    SELECT format('ALTER TYPE %I.%I OWNER TO %I', ns.nspname, t.typname, me_name)
      FROM pg_type t JOIN ns ON ns.oid = t.typnamespace
      WHERE t.typtype IN ('e','d','r') AND t.typowner IN (SELECT oid FROM foreigner)
        AND NOT EXISTS (SELECT 1 FROM pg_depend WHERE classid = 'pg_type'::regclass AND objid = t.oid AND deptype = 'e')
  LOOP
    EXECUTE cmd;
  END LOOP;
END $uwas$;`

var pgMissingRoleRE = regexp.MustCompile(`role "([^"]+)" does not exist`)

// pgImportError words a failed import; undone tells that it changed nothing.
func pgImportError(err error, out string, undone bool) error {
	out = strings.TrimSpace(out)
	what := "docker import: "
	if undone {
		what += "nothing was changed: "
	}
	if m := pgMissingRoleRE.FindStringSubmatch(out); m != nil {
		return fmt.Errorf(what+"the dump belongs to the user %q, which this container does not have: create a database with that user first, or make the dump with --no-owner --no-acl: %w — %s", m[1], err, out)
	}
	return fmt.Errorf(what+"%w — %s", err, out)
}
