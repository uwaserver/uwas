package migrate

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// wpNetwork is what the wp-config.php of a WordPress multisite network says
// about it.
type wpNetwork struct {
	current string // DOMAIN_CURRENT_SITE, "" when it is not a plain value
	prefix  string // $table_prefix, "" when it could not be read
}

var (
	wpMultisiteOnRe  = regexp.MustCompile(`(?i)^\s*(?:true|['"]?1['"]?)\s*\)$`)
	wpTablePrefixRe  = regexp.MustCompile(`(?m)^\s*\$table_prefix\s*=\s*['"]([A-Za-z0-9_]+)['"]\s*;`)
	errNoTablePrefix = errors.New("no table prefix found in wp-config.php")
)

// readWPNetwork returns nil for a site that is no multisite network.
func readWPNetwork(path string) *wpNetwork {
	data, err := readWPConfigNoFollow(path)
	if err != nil {
		return nil
	}
	src := string(data)
	calls, _ := findPHPDefines(src, "MULTISITE")
	if len(calls) == 0 {
		return nil
	}
	call := src[calls[0][0]:calls[0][1]]
	if !wpMultisiteOnRe.MatchString(call[strings.Index(call, ",")+1:]) {
		return nil
	}
	net := &wpNetwork{}
	net.current, _ = phpDefineLiteral(src, "DOMAIN_CURRENT_SITE")
	if m := wpTablePrefixRe.FindAllStringSubmatch(src, -1); len(m) > 0 {
		net.prefix = m[len(m)-1][1]
	}
	return net
}

// domain is the network's host name.
func (n *wpNetwork) domain(source string) string {
	if n.current != "" {
		return n.current
	}
	return source
}

// move gives a cloned network its new host name. WordPress keeps that in
// DOMAIN_CURRENT_SITE and in the network's tables, and sends a visitor of any
// other host to it: the clone led to the live site, whose content was then
// edited in the belief that it was the copy (F73555). WP_HOME and WP_SITEURL do
// not belong here, they would apply to every site of the network.
func (n *wpNetwork) move(req CloneRequest, dbCloned bool, path string, log *strings.Builder) error {
	from, to := n.domain(req.SourceDomain), req.TargetDomain
	data, err := readWPConfigNoFollow(path)
	if err != nil {
		return err
	}
	content := string(data)
	for _, key := range []string{"WP_HOME", "WP_SITEURL"} {
		content = removePHPDefines(content, key)
	}
	quoted := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(to)
	content, count, unterminated := replacePHPDefines(content, "DOMAIN_CURRENT_SITE", "define('DOMAIN_CURRENT_SITE', '"+quoted+"')")
	if err := writeWPConfigNoFollow(path, []byte(content), 0600); err != nil {
		return err
	}
	if count == 0 || unterminated {
		return errors.New("no DOMAIN_CURRENT_SITE to rewrite in wp-config.php")
	}
	if req.TargetDB == "" || !dbCloned {
		return nil // no database of its own; that is reported already
	}
	if n.prefix == "" {
		return errNoTablePrefix
	}

	run := func(sql string) (string, error) { return cloneSQL(req.DBContainer, req.TargetDB, sql) }
	table := func(name string) string { return sqlIdent(n.prefix + name) }
	f, t := sqlString(from), sqlString(to)
	out, err := run("SELECT blog_id FROM " + table("blogs"))
	if err != nil {
		return err
	}
	var sql strings.Builder
	fmt.Fprintf(&sql, "UPDATE %s SET domain='%s' WHERE domain='%s';\n", table("site"), t, f)
	fmt.Fprintf(&sql, "UPDATE %s SET meta_value=REPLACE(meta_value,'%s','%s') WHERE meta_key='siteurl';\n", table("sitemeta"), f, t)
	for _, line := range strings.Fields(out) {
		id, err := strconv.Atoi(line)
		if err != nil {
			continue
		}
		options := "options"
		if id > 1 {
			options = fmt.Sprintf("%d_options", id)
		}
		fmt.Fprintf(&sql, "UPDATE %s SET option_value=REPLACE(option_value,'%s','%s') WHERE option_name IN ('home','siteurl');\n", table(options), f, t)
	}
	// Sites on subdomains keep theirs below the new host.
	fmt.Fprintf(&sql, "UPDATE %s SET domain=CONCAT(LEFT(domain,CHAR_LENGTH(domain)-CHAR_LENGTH('%s')),'%s') WHERE domain='%s' OR RIGHT(domain,CHAR_LENGTH('%s')+1)='.%s';\n", table("blogs"), f, t, f, f, f)
	if _, err := run(sql.String()); err != nil {
		return err
	}
	fmt.Fprintf(log, "Multisite network moved from %s to %s; sites on subdomains need these added as aliases\n", from, to)
	return nil
}

// cloneSQL runs sql in the cloned database db.
func cloneSQL(container, db, sql string) (string, error) {
	if container != "" {
		return containerSQL(container, "USE "+sqlIdent(db)+";\n"+sql)
	}
	for _, client := range []string{"mariadb", "mysql"} {
		bin, err := execLookPathFn(client)
		if err != nil {
			continue
		}
		cmd := execCommandFn(bin, "--binary-mode", "-u", "root", "-N", "-B", db)
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	return "", errors.New("mysql client not found")
}
