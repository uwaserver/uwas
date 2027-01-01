package database

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Testable hook for docker.go — replaced in tests.
var dockerExecCommandFn = exec.Command

// DockerDBEngine represents a supported database engine.
type DockerDBEngine string

const (
	EngineMariaDB    DockerDBEngine = "mariadb"
	EngineMySQL      DockerDBEngine = "mysql"
	EnginePostgreSQL DockerDBEngine = "postgresql"
)

// DockerDBContainer represents a running database container.
type DockerDBContainer struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Engine   DockerDBEngine `json:"engine"`
	Image    string         `json:"image"`
	Port     int            `json:"port"`
	Status   string         `json:"status"`
	Running  bool           `json:"running"`
	RootPass string         `json:"root_pass,omitempty"`
	DataDir  string         `json:"data_dir,omitempty"`
}

const containerPrefix = "uwas-db-"

// createdContainerRe finds the container ID `docker run -d` prints.
var createdContainerRe = regexp.MustCompile(`(?m)^[0-9a-f]{64}$`)

// DockerAvailable checks if Docker is installed and running.
func DockerAvailable() bool {
	out, err := dockerExecCommandFn("docker", "info", "--format", "{{.ServerVersion}}").Output()
	return err == nil && len(strings.TrimSpace(string(out))) > 0
}

// DockerInstalled reports whether the docker client is on this host, running
// daemon or not.
func DockerInstalled() bool {
	_, err := execLookPathFn("docker")
	return err == nil
}

// DockerVersion returns Docker version string.
func DockerVersion() string {
	out, _ := dockerExecCommandFn("docker", "version", "--format", "{{.Server.Version}}").Output()
	return strings.TrimSpace(string(out))
}

// imageForEngine returns the Docker image for a given engine.
func imageForEngine(engine DockerDBEngine) string {
	switch engine {
	case EngineMariaDB:
		return "mariadb:11"
	case EngineMySQL:
		return "mysql:8"
	case EnginePostgreSQL:
		return "postgres:16"
	default:
		return ""
	}
}

// dockerNameExists reports whether newline-separated docker output (a list of
// container names from `--format {{.Names}}`) contains target exactly. It exists
// because Docker's name filter matches substrings, so the caller must confirm an
// exact hit.
func dockerNameExists(out, target string) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == target {
			return true
		}
	}
	return false
}

// SupportedDockerEngine reports whether engine names an image UWAS can run.
func SupportedDockerEngine(engine DockerDBEngine) bool { return imageForEngine(engine) != "" }

// CreateDockerDB creates and starts a new database container.
func CreateDockerDB(engine DockerDBEngine, name string, port int, rootPass, dataDir string) (*DockerDBContainer, error) {
	image := imageForEngine(engine)
	if image == "" {
		return nil, invalidInputf("unsupported engine: %s", engine)
	}
	if port < 1 || port > 65535 {
		return nil, invalidInputf("port must be between 1 and 65535")
	}

	containerName := containerPrefix + name

	// Check if already exists. Docker's `name` filter is a substring/regex match,
	// so it also returns e.g. uwas-db-foobar when creating uwas-db-foo — compare
	// the returned names exactly to avoid a false "already exists".
	if out, _ := dockerExecCommandFn("docker", "ps", "-a", "--filter", "name="+containerName, "--format", "{{.Names}}").Output(); dockerNameExists(string(out), containerName) {
		return nil, conflictError(fmt.Sprintf("container %s already exists", containerName))
	}

	args := []string{
		"run", "-d",
		"--name", containerName,
		"-p", fmt.Sprintf("127.0.0.1:%d:%d", port, defaultPort(engine)),
		"--restart", "unless-stopped",
	}

	if dataDir != "" {
		args = append(args, "-v", fmt.Sprintf("%s:/var/lib/%s", dataDir, volumePath(engine)))
	}

	// Engine-specific env vars. The root password is referenced by name only
	// ("-e VAR") and its value is supplied through the docker CLI's environment,
	// so it is never written to the `docker run` command line (/proc/<pid>/cmdline).
	var secretEnv []string
	switch engine {
	case EngineMariaDB, EngineMySQL:
		args = append(args, "-e", "MYSQL_ROOT_PASSWORD")
		secretEnv = append(secretEnv, "MYSQL_ROOT_PASSWORD="+rootPass)
	case EnginePostgreSQL:
		args = append(args, "-e", "POSTGRES_PASSWORD")
		secretEnv = append(secretEnv, "POSTGRES_PASSWORD="+rootPass)
	}

	args = append(args, image)

	cmd := dockerExecCommandFn("docker", args...)
	if len(secretEnv) > 0 {
		env := cmd.Env
		if env == nil {
			env = os.Environ()
		}
		cmd.Env = append(env, secretEnv...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		// With the port taken the container was created but not started, and
		// its name made every retry fail as existing. Docker prints the ID of
		// what this run created on a line of its own; without -f a running
		// container is never removed, and -v takes only its unnamed volume (F73042).
		if id := createdContainerRe.Find(out); id != nil {
			dockerExecCommandFn("docker", "rm", "-v", string(id)).Run()
		}
		return nil, fmt.Errorf("docker run: %s — %w", strings.TrimSpace(string(out)), err)
	}

	containerID := strings.TrimSpace(string(out))
	if len(containerID) > 12 {
		containerID = containerID[:12]
	}

	return &DockerDBContainer{
		ID:       containerID,
		Name:     containerName,
		Engine:   engine,
		Image:    image,
		Port:     port,
		Status:   "running",
		Running:  true,
		RootPass: rootPass,
		DataDir:  dataDir,
	}, nil
}

func defaultPort(engine DockerDBEngine) int {
	switch engine {
	case EnginePostgreSQL:
		return 5432
	default:
		return 3306
	}
}

func volumePath(engine DockerDBEngine) string {
	switch engine {
	case EnginePostgreSQL:
		return "postgresql/data"
	default:
		return "mysql"
	}
}

// ListDockerDBs lists all UWAS-managed database containers.
func ListDockerDBs() ([]DockerDBContainer, error) {
	out, err := dockerExecCommandFn("docker", "ps", "-a",
		"--filter", "name="+containerPrefix,
		"--format", "{{json .}}",
	).Output()
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w", err)
	}

	var containers []DockerDBContainer
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		var raw struct {
			ID     string `json:"ID"`
			Names  string `json:"Names"`
			Image  string `json:"Image"`
			Status string `json:"Status"`
			Ports  string `json:"Ports"`
			State  string `json:"State"`
		}
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		// The name filter above is a substring match; keep only containers
		// that carry the managed prefix (others cannot be addressed by the
		// start/stop/remove helpers, which add the prefix themselves).
		if !strings.HasPrefix(raw.Names, containerPrefix) {
			continue
		}

		c := DockerDBContainer{
			ID:      raw.ID,
			Name:    raw.Names,
			Image:   raw.Image,
			Status:  raw.Status,
			Port:    publishedHostPort(raw.Ports),
			Running: raw.State == "running",
		}

		// Detect engine from image
		switch {
		case strings.Contains(raw.Image, "mariadb"):
			c.Engine = EngineMariaDB
		case strings.Contains(raw.Image, "mysql"):
			c.Engine = EngineMySQL
		case strings.Contains(raw.Image, "postgres"):
			c.Engine = EnginePostgreSQL
		}

		containers = append(containers, c)
	}
	return containers, nil
}

// publishedHostPort returns the first published host port from docker's
// `Ports` column ("127.0.0.1:3307->3306/tcp, [::1]:3307->3306/tcp"), or 0.
func publishedHostPort(ports string) int {
	for _, m := range strings.Split(ports, ",") {
		host, _, ok := strings.Cut(strings.TrimSpace(m), "->")
		if !ok {
			continue
		}
		if i := strings.LastIndex(host, ":"); i >= 0 {
			if n, err := strconv.Atoi(host[i+1:]); err == nil {
				return n
			}
		}
	}
	return 0
}

// StartDockerDB starts a stopped container.
func StartDockerDB(name string) error {
	out, err := dockerExecCommandFn("docker", "start", containerPrefix+name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker start: %s — %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// StopDockerDB stops a running container.
func StopDockerDB(name string) error {
	out, err := dockerExecCommandFn("docker", "stop", "-t", "10", containerPrefix+name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker stop: %s — %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// dockerContainerImage returns the image a managed container runs.
func dockerContainerImage(containerName string) (string, error) {
	fullName := containerName
	if !strings.HasPrefix(fullName, containerPrefix) {
		fullName = containerPrefix + containerName
	}
	inspectOut, err := dockerExecCommandFn("docker", "inspect", "--format", "{{.Config.Image}}", fullName).Output()
	if err != nil {
		return "", fmt.Errorf("docker inspect: %w", err)
	}
	return strings.TrimSpace(string(inspectOut)), nil
}

// DockerDBExecSQL runs SQL inside a Docker database container.
func DockerDBExecSQL(containerName, sql string) (string, error) {
	fullName := containerName
	if !strings.HasPrefix(fullName, containerPrefix) {
		fullName = containerPrefix + containerName
	}

	// Detect engine from container image
	image, err := dockerContainerImage(fullName)
	if err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	if strings.Contains(image, "postgres") {
		// Feed SQL via stdin — avoids argv exposure of SQL text in /proc/<pid>/cmdline.
		// psql -f - reads SQL from stdin, which matches the MariaDB approach below.
		// Without ON_ERROR_STOP psql exits 0 after a failed statement, so a
		// rejected CREATE/DROP DATABASE was reported as done (F67100).
		cmd = dockerExecCommandFn("docker", "exec", "-i", fullName, "psql", "-U", "postgres", "-v", "ON_ERROR_STOP=1", "-t", "-f", "-")
		cmd.Stdin = strings.NewReader(sql)
	} else {
		// Use stdin to pass SQL — avoids shell escaping issues entirely. Select
		// the client by availability and exec exactly one: the old
		// `mariadb || mysql` fell back on ANY non-zero exit, so a SQL error from
		// mariadb triggered mysql, which then read the already-consumed stdin,
		// ran nothing, and exited 0 — masking the failure as success (callers
		// like DockerDBCreateDatabase then returned creds for a DB never created).
		cmd = dockerExecCommandFn("docker", "exec", "-i", fullName, "sh", "-c",
			`if command -v mariadb >/dev/null 2>&1; then exec mariadb -u root -p"$MYSQL_ROOT_PASSWORD" --batch --skip-column-names; else exec mysql -u root -p"$MYSQL_ROOT_PASSWORD" --batch --skip-column-names; fi`)
		cmd.Stdin = strings.NewReader(sql)
	}

	// The client's messages are kept apart from the rows: a warning is not a
	// row, but the reason of a failure belongs in the error (F73215).
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("docker exec sql: %w — %s", err, strings.TrimSpace(stderr.String()+string(out)))
	}
	return string(out), nil
}

// DockerDBListDatabases lists databases in a Docker container.
func DockerDBListDatabases(containerName string) ([]DBInfo, error) {
	sql := `SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('information_schema','mysql','performance_schema','sys')`
	// In Postgres information_schema.schemata lists the connected database's
	// schemas (pg_catalog, public, ...), not its databases (F67101).
	image, err := dockerContainerImage(containerName)
	if err != nil {
		return nil, fmt.Errorf("list databases in container %q: %w", containerName, err)
	}
	if strings.Contains(image, "postgres") {
		sql = `SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'`
	}
	out, err := DockerDBExecSQL(containerName, sql)
	if err != nil {
		return nil, fmt.Errorf("list databases in container %q: %w", containerName, err)
	}
	var dbs []DBInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		dbs = append(dbs, DBInfo{Name: strings.TrimSpace(line)})
	}
	return dbs, nil
}

// DockerDBCreateDatabase creates a database inside a Docker container.
func DockerDBCreateDatabase(containerName, dbName, user, password string) (*CreateResult, error) {
	if password == "" {
		var pwErr error
		password, pwErr = generateDBPassword()
		if pwErr != nil {
			return nil, fmt.Errorf("docker create database: %w", pwErr)
		}
	}
	if user == "" {
		user = dbName
	}
	// Validate identifiers (defense-in-depth, mirroring the native path) before
	// interpolating into SQL — backticking alone is not a substitute.
	if !ValidDBIdentifier(dbName) {
		return nil, invalidInputf("invalid database name %q", dbName)
	}
	if !ValidDBIdentifier(user) {
		return nil, invalidInputf("invalid database user %q", user)
	}
	if strings.ContainsRune(password, 0) {
		return nil, invalidInputf("invalid password: null byte not allowed")
	}
	image, err := dockerContainerImage(containerName)
	if err != nil {
		return nil, fmt.Errorf("create database %q in container %q: %w", dbName, containerName, err)
	}
	if strings.Contains(image, "postgres") {
		return dockerPGCreateDatabase(containerName, dbName, user, password)
	}
	// IF NOT EXISTS would silently attach the new account to a schema that may
	// belong to another site. Refuse an existing schema before creating or
	// granting anything, matching the native database path.
	dbExistsOut, err := DockerDBExecSQL(containerName, fmt.Sprintf(
		"SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = '%s'", escapeSQL(dbName)))
	if err != nil {
		return nil, fmt.Errorf("create database %q in container %q: look up database: %w", dbName, containerName, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(dbExistsOut), "\n") {
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n > 0 {
			return nil, fmt.Errorf("create database %q in container %q: %w", dbName, containerName, ErrDatabaseExists)
		}
	}
	// CREATE USER IF NOT EXISTS leaves an existing account untouched, so the
	// password returned below would never have been set while that account
	// (possibly another site's) was granted on the new database; refuse it
	// as CreateDatabase does (F21701).
	existsOut, err := DockerDBExecSQL(containerName, fmt.Sprintf(
		"SELECT COUNT(*) FROM mysql.user WHERE User = '%s' AND Host = '%%'", escapeSQL(user)))
	if err != nil {
		return nil, fmt.Errorf("create database %q (user %q) in container %q: look up user: %w", dbName, user, containerName, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(existsOut), "\n") {
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n > 0 {
			return nil, fmt.Errorf("create database %q in container %q: %w: %s@%%", dbName, containerName, ErrUserExists, user)
		}
	}
	// The account comes first, as in CreateDatabase (F72925).
	sql := fmt.Sprintf(
		"CREATE USER '%s'@'%%' IDENTIFIED BY '%s'; "+
			"CREATE DATABASE %s CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci; "+
			"GRANT ALL ON %s.* TO '%s'@'%%'; FLUSH PRIVILEGES;",
		escapeSQL(user), escapeSQL(password), backtick(dbName), grantDBIdent(dbName), escapeSQL(user))

	if _, err := DockerDBExecSQL(containerName, sql); err != nil {
		return nil, fmt.Errorf("create database %q (user %q) in container %q: %w", dbName, user, containerName, err)
	}
	return &CreateResult{Name: dbName, User: user, Password: password, Host: containerName}, nil
}

// pgLiteral quotes s as a PostgreSQL string literal. With
// standard_conforming_strings (the default since 9.1) only the quote needs
// doubling; escapeSQL's backslash escaping would change the value.
func pgLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// pgIdent quotes a validated name as a PostgreSQL identifier.
func pgIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// dockerPGCreateDatabase creates a login role and a database it owns in a
// PostgreSQL container. The MySQL statements used for every engine failed
// there, after the UI had already been shown credentials for a database that
// was never created (#130).
func dockerPGCreateDatabase(containerName, dbName, user, password string) (*CreateResult, error) {
	count := func(sql string) (int, error) {
		out, err := DockerDBExecSQL(containerName, sql)
		if err != nil {
			return 0, err
		}
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil {
				return n, nil
			}
		}
		return 0, fmt.Errorf("unexpected psql output %q", strings.TrimSpace(out))
	}
	n, err := count("SELECT COUNT(*) FROM pg_database WHERE datname = " + pgLiteral(dbName))
	if err != nil {
		return nil, fmt.Errorf("create database %q in container %q: look up database: %w", dbName, containerName, err)
	}
	if n > 0 {
		return nil, fmt.Errorf("create database %q in container %q: %w", dbName, containerName, ErrDatabaseExists)
	}
	if n, err = count("SELECT COUNT(*) FROM pg_roles WHERE rolname = " + pgLiteral(user)); err != nil {
		return nil, fmt.Errorf("create database %q (user %q) in container %q: look up user: %w", dbName, user, containerName, err)
	}
	if n > 0 {
		return nil, fmt.Errorf("create database %q in container %q: %w: %s", dbName, containerName, ErrUserExists, user)
	}
	if _, err := DockerDBExecSQL(containerName, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD %s;", pgIdent(user), pgLiteral(password))); err != nil {
		return nil, fmt.Errorf("create user %q in container %q: %w", user, containerName, err)
	}
	// CREATE DATABASE cannot run inside a transaction block, so it is its own
	// psql run; on failure the role just created is removed again.
	if _, err := DockerDBExecSQL(containerName, fmt.Sprintf("CREATE DATABASE %s OWNER %s;", pgIdent(dbName), pgIdent(user))); err != nil {
		_, _ = DockerDBExecSQL(containerName, "DROP ROLE IF EXISTS "+pgIdent(user)+";")
		return nil, fmt.Errorf("create database %q (user %q) in container %q: %w", dbName, user, containerName, err)
	}
	return &CreateResult{Name: dbName, User: user, Password: password, Host: containerName}, nil
}

// DockerDBDropDatabase drops a database from a Docker container, with the grants
// on it and the account DockerDBCreateDatabase named after it, unless another
// database uses that account (F73101).
func DockerDBDropDatabase(containerName, dbName string) error {
	if !ValidDBIdentifier(dbName) {
		return invalidInputf("invalid database name %q", dbName)
	}
	run := func(sql string) (string, error) { return DockerDBExecSQL(containerName, sql) }
	image, err := dockerContainerImage(containerName)
	postgres := err == nil && strings.Contains(image, "postgres")
	var sql string
	if postgres {
		sql = fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE);", pgIdent(dbName))
	} else {
		sql = schemaRevokeSQL(run, dbName) + fmt.Sprintf("DROP DATABASE IF EXISTS %s;", backtick(dbName))
		_, protected := protectedMySQLUsers[dbName]
		if !protected && !usedByOtherSchema(run, dbName, dbName, "%") {
			sql += fmt.Sprintf(" DROP USER IF EXISTS '%s'@'%%';", escapeSQL(dbName))
		}
		sql += " FLUSH PRIVILEGES;"
	}
	if _, err := run(sql); err != nil {
		return fmt.Errorf("drop database %q in container %q: %w", dbName, containerName, err)
	}
	if postgres {
		// The server refuses this while the role owns or may use anything
		// else, and then the role has to stay.
		_, _ = run(fmt.Sprintf("DROP ROLE IF EXISTS %s;", pgIdent(dbName)))
	}
	return nil
}

// DockerDBExport exports a database from a Docker container as SQL dump.
// Use "--all-databases" as dbName to dump everything.
func DockerDBExport(containerName, dbName string) (string, error) {
	var out strings.Builder
	if err := DockerDBExportTo(containerName, dbName, &out); err != nil {
		return "", err
	}
	return out.String(), nil
}

// DockerDBExportTo writes the dump DockerDBExport returns to w as it comes, for
// databases that may not fit into memory (F73612). After an error, w may hold a
// part of it.
func DockerDBExportTo(containerName, dbName string, w io.Writer) error {
	fullName := containerName
	if !strings.HasPrefix(fullName, containerPrefix) {
		fullName = containerPrefix + containerName
	}
	dbArg := "--all-databases"
	pgDump := "pg_dumpall -U postgres"
	if dbName != dbArg {
		var err error
		if dbArg, err = dockerDBNameArg(dbName); err != nil {
			return err
		}
		// Like a MySQL dump, it replaces what the database holds: without
		// --clean, importing it into its own database failed at the first
		// existing table (F73468).
		pgDump = "pg_dump -U postgres --clean --if-exists " + dbArg
	}
	// Probe for the client and exec exactly one (same pattern as
	// DockerDBExecSQL): the old `mysqldump || mariadb-dump` fell back on ANY
	// non-zero exit, so a mid-dump failure concatenated a partial dump with a
	// full second dump — a corrupt export reported as success. Stderr is not
	// discarded so failures stay diagnosable. A PostgreSQL container has neither
	// MySQL client, only its own (F72923).
	cmd := dockerExecCommandFn("docker", "exec", fullName, "sh", "-c",
		fmt.Sprintf(`if command -v pg_dump >/dev/null 2>&1; then exec %s; elif command -v mariadb-dump >/dev/null 2>&1; then exec mariadb-dump -u root -p"$MYSQL_ROOT_PASSWORD" --single-transaction --routines --events --triggers %s; else exec mysqldump -u root -p"$MYSQL_ROOT_PASSWORD" --single-transaction --routines --events --triggers %s; fi`,
			pgDump, dbArg, dbArg))
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = w, &stderr
	if err := cmd.Run(); err != nil {
		if reason := strings.TrimSpace(stderr.String()); reason != "" {
			return fmt.Errorf("docker database dump: %w — %s", err, reason)
		}
		return fmt.Errorf("docker database dump: %w", err)
	}
	return nil
}

// DockerDBImport imports SQL into a database inside a Docker container.
func DockerDBImport(containerName, dbName string, sql []byte) error {
	return DockerDBImportFrom(containerName, dbName, bytes.NewReader(sql)) // the upload as is, no string copies (F72302)
}

// DockerDBImportFrom is DockerDBImport for a dump that is not in memory, such as
// an open file (F73670).
func DockerDBImportFrom(containerName, dbName string, dump io.ReadSeeker) error {
	fullName := containerName
	if !strings.HasPrefix(fullName, containerPrefix) {
		fullName = containerPrefix + containerName
	}
	dbArg, err := dockerDBNameArg(dbName)
	if err != nil {
		return err
	}
	image, err := dockerContainerImage(fullName)
	var cmd *exec.Cmd
	if err == nil && strings.Contains(image, "postgres") {
		// A PostgreSQL container has no MySQL client, only its own (F73241).
		// Without ON_ERROR_STOP psql exits 0 after a failed statement.
		reconnects := false // which ends the transaction
		check := func(name string, line []byte) error {
			reconnects = reconnects || pgConnectRE.Match(line)
			return pgDumpTargetError(name, line)
		}
		if err := checkDump(dbName, dump, check); err != nil {
			return err
		}
		// One transaction: a dump that failed half-way left the tables it had
		// dropped missing.
		cmd = dockerExecCommandFn("docker", "exec", "-i", fullName, "sh", "-c",
			"exec psql -X -q -1 -U postgres -v ON_ERROR_STOP=1 -d "+dbArg+` -f - -c "$1"`, "sh", pgTakeOwnershipSQL)
		cmd.Stdin = dump
		if out, err := cmd.CombinedOutput(); err != nil {
			return pgImportError(err, string(out), !reconnects)
		}
		return nil
	} else {
		if err := checkDump(dbName, dump, dumpTargetError); err != nil {
			return err
		}
		// Probe for the client and exec exactly one (same pattern as
		// DockerDBExecSQL): the old `mysql || mariadb` masked failures — if mysql
		// failed mid-import it had already consumed stdin, so mariadb ran on empty
		// stdin and exited 0, reporting a failed import as success. Stderr is not
		// discarded so failures stay diagnosable.
		// --binary-mode: client commands in the dump ("\! cmd") stay inert.
		cmd = dockerExecCommandFn("docker", "exec", "-i", fullName, "sh", "-c",
			fmt.Sprintf(`if command -v mariadb >/dev/null 2>&1; then exec mariadb --binary-mode -u root -p"$MYSQL_ROOT_PASSWORD" %s; else exec mysql --binary-mode -u root -p"$MYSQL_ROOT_PASSWORD" %s; fi`,
				dbArg, dbArg))
	}
	cmd.Stdin = dump
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker import: %w — %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// pgConnectRE matches psql's command for switching to another database, as
// pg_dump --create and pg_dumpall write it.
var pgConnectRE = regexp.MustCompile(`(?m)^[ \t]*\\c(?:onnect)?[ \t]+([^\r\n]+)`)

// pgDumpTargetError is dumpTargetError for PostgreSQL, where CREATE SCHEMA is
// a part of the database and only \connect leaves it.
func pgDumpTargetError(name string, line []byte) error {
	if m := pgConnectRE.FindSubmatch(line); m != nil {
		if other := strings.TrimSpace(string(m[1])); strings.Trim(other, `"`) != name {
			return invalidInputf("this dump targets another database (\\connect %s); remove that line, or import a dump of %q alone", other, name)
		}
	}
	return nil
}

// dockerDBNameArg returns name for use as the client's database argument, or
// an error. It rejects rather than strips: stripping made "mysql." target the
// `mysql` schema the caller's guard had refused, "shop.prod" target `shopprod`,
// and a leading '-' reach the client as an option (e.g. -h<host>).
func dockerDBNameArg(name string) (string, error) {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, "-") || containerName_safe(name) != name {
		return "", invalidInputf("invalid database name %q", name)
	}
	return name, nil
}

func containerName_safe(name string) string {
	// Basic sanitization for shell safety
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return -1
	}, name)
}

// RemoveDockerDB stops and removes a container with its data, as the panel says:
// without -v the unnamed volume stayed on the disk. A data directory given by
// the user is kept.
func RemoveDockerDB(name string) error {
	// Stop first (ignore error if already stopped)
	dockerExecCommandFn("docker", "stop", "-t", "5", containerPrefix+name).Run()
	time.Sleep(500 * time.Millisecond)

	out, err := dockerExecCommandFn("docker", "rm", "-f", "-v", containerPrefix+name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker rm: %s — %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}
