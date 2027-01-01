package database

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestPGImportErrorNamesTheMissingUser(t *testing.T) {
	cause := errors.New("exit status 3")
	err := pgImportError(cause, `ERROR:  role "shop" does not exist`, true)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), `user "shop"`) || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("error = %v", err)
	}
	// After a \connect the import is no longer one transaction.
	if err := pgImportError(cause, "ERROR: x", false); strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("error = %v", err)
	}
}

// The panel says the container is removed with its data.
func TestRemoveDockerDBRemovesTheData(t *testing.T) {
	saveDockerHook(t)
	var calls []string
	dockerExecCommandFn = func(_ string, a ...string) *exec.Cmd {
		calls = append(calls, strings.Join(a, " "))
		return exec.Command("true")
	}
	if err := RemoveDockerDB("shop"); err != nil {
		t.Fatal(err)
	}
	if got := calls[len(calls)-1]; got != "rm -f -v uwas-db-shop" {
		t.Errorf("ran docker %s", got)
	}
}
