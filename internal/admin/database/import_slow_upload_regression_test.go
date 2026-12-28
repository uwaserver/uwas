package database

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/uwaserver/uwas/internal/database"
	"github.com/uwaserver/uwas/internal/respond"
)

// slowUpload sends n lines, one every gap.
type slowUpload struct {
	n   int
	gap time.Duration
}

func (s *slowUpload) Read(p []byte) (int, error) {
	if s.n == 0 {
		return 0, io.EOF
	}
	s.n--
	time.Sleep(s.gap)
	return copy(p, "-- filler\n"), nil
}

// F73464: the admin server gives a request 30 seconds to arrive, the body
// included, so a dump of the allowed 256 MB failed on any line slower than
// about 70 Mbit/s. An upload that keeps moving is now taken.
func TestImportTakesASlowUpload(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no client and no docker: nothing is imported
	h := New(&guardDeps{})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /native/{name}", h.Import)
	mux.HandleFunc("POST /docker/{name}/{db}", h.DockerImport)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ReadTimeout = 400 * time.Millisecond
	srv.Start()
	defer srv.Close()
	post := func(path string, body io.Reader) string {
		resp, err := http.Post(srv.URL+path, "application/sql", body)
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return strings.TrimSpace(string(b))
	}
	for path, want := range map[string]string{"/native/shop": "client not found", "/docker/c1/shop": "docker"} {
		if got := post(path, strings.NewReader("-- x\n")); !strings.Contains(got, want) {
			t.Fatalf("control: %s: %s", path, got)
		}
		t.Log("CONTROL OK")
		if got := post(path, &slowUpload{n: 10, gap: 100 * time.Millisecond}); !strings.Contains(got, want) {
			t.Errorf("%s: EXPECTED: the dump reaches the client (%q)\nACTUAL: %s\nPROBLEM CONFIRMED", path, want, got)
		}
	}
	// A sender that stops is still cut off.
	old := respond.UploadIdleTimeout
	respond.UploadIdleTimeout = 200 * time.Millisecond
	defer func() { respond.UploadIdleTimeout = old }()
	start := time.Now()
	if got := post("/native/shop", &slowUpload{n: 2, gap: 3 * time.Second}); strings.Contains(got, "client not found") {
		t.Errorf("a stalled upload was taken after %v: %s", time.Since(start), got)
	}
}

type realDropDeps struct{ guardDeps }

func (d *realDropDeps) DropDB(name, user, host string) error {
	return dbpkg.DropDatabase(name, user, host)
}

// F73466: a name the validators refuse is the caller's fault, as in every other
// database endpoint; these two answered 500.
func TestDropAndRemoteAccessRefusedNamesAreBadRequests(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	drop := func(name string) int {
		r := httptest.NewRequest(http.MethodDelete, "/", nil)
		r.SetPathValue("name", name)
		w := httptest.NewRecorder()
		New(&realDropDeps{}).Drop(w, r)
		return w.Code
	}
	remote := func(body string) int {
		w := httptest.NewRecorder()
		New(&guardDeps{}).RemoteAccess(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		return w.Code
	}
	if a, b := drop("shop"), remote(`{"user":"shop"}`); a != 500 || b != 500 {
		t.Fatalf("control: no server: %d, %d", a, b)
	}
	if !errors.Is(dbpkg.DropDatabase("my-db", "", ""), dbpkg.ErrInvalidInput) {
		t.Fatal("control: not marked as invalid input")
	}
	t.Log("CONTROL OK")
	if got := drop("my-db"); got != 400 {
		t.Errorf("drop: EXPECTED: 400\nACTUAL: %d\nPROBLEM CONFIRMED", got)
	}
	if got := remote(`{"user":"bad-user"}`); got != 400 {
		t.Errorf("remote access: EXPECTED: 400\nACTUAL: %d\nPROBLEM CONFIRMED", got)
	}
}
