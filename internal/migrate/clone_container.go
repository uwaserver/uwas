package migrate

import (
	"fmt"
	"strings"

	"github.com/uwaserver/uwas/internal/database"
)

// Hooks for tests, which have no docker.
var (
	containerDBs    = database.DockerDBListDatabases
	containerCreate = database.DockerDBCreateDatabase
	containerExport = database.DockerDBExport
	containerImport = database.DockerDBImport
	containerDrop   = database.DockerDBDropDatabase
	containerSQL    = database.DockerDBExecSQL
)

// maxContainerDBName keeps the schema name usable as the account name too,
// which MySQL limits to 32 characters: dropping the database then removes both.
const maxContainerDBName = 32

// deriveContainerDBName is deriveCloneDBName for a database container.
func deriveContainerDBName(container, domain string) string {
	name := strings.NewReplacer(".", "_", "-", "_").Replace(domain) + "_db"
	if len(name) > maxContainerDBName {
		return database.DisambiguatedName(name, domain, maxContainerDBName)
	}
	dbs, _ := containerDBs(container)
	for _, db := range dbs {
		if db.Name == name {
			return database.DisambiguatedName(name, domain, maxContainerDBName)
		}
	}
	return name
}

// cloneDBInContainer copies srcDB to the new database dstDB with an account of
// its own, inside one UWAS database container (F73551).
func cloneDBInContainer(container, srcDB, dstDB, user, pass string, log *strings.Builder) error {
	dump, err := containerExport(container, srcDB)
	if err != nil {
		return fmt.Errorf("dump %s: %w", srcDB, err)
	}
	fmt.Fprintf(log, "Dump: %d bytes\n", len(dump))
	if _, err := containerCreate(container, dstDB, user, pass); err != nil {
		return err
	}
	if err := containerImport(container, dstDB, []byte(dump)); err != nil {
		// Half-filled, it would be in the way of every retry (F73103).
		if derr := containerDrop(container, dstDB); derr != nil {
			fmt.Fprintf(log, "WARNING: cleanup after the failed import: %s\n", derr)
		}
		return fmt.Errorf("import to %s: %w", dstDB, err)
	}
	return nil
}
