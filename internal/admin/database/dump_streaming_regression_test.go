package database

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const streamedDumpSize = 48 << 20

// streamingFakes puts fake docker and MariaDB clients first in PATH. A dump is
// $FAKE_DUMP bytes, written after $FAKE_WAIT seconds; an import wants 48 MB.
func streamingFakes(t *testing.T) (tmp string) {
	t.Helper()
	bin := t.TempDir()
	const dump = "sleep \"$FAKE_WAIT\"; exec head -c \"$FAKE_DUMP\" /dev/zero\n"
	const load = "[ \"$(wc -c)\" -eq 50331648 ] || { echo 'dump incomplete'; exit 1; }\n"
	for name, body := range map[string]string{
		"docker":       "case \"$1 $2\" in inspect*) echo mariadb:11;; 'exec -i') " + load + ";; *) " + dump + ";; esac\n",
		"mariadb-dump": dump,
		"mariadb":      load,
		// Tried after the two above: a host with the real ones would answer.
		"mysqldump": dump,
		"mysql":     load,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tmp = t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TMPDIR", tmp)
	t.Setenv("FAKE_DUMP", "50331648")
	t.Setenv("FAKE_WAIT", "0")
	return tmp
}

type countingResponse struct {
	header http.Header
	code   int
	n      int64
	text   string
}

func (c *countingResponse) Header() http.Header  { return c.header }
func (c *countingResponse) WriteHeader(code int) { c.code = code }
func (c *countingResponse) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	if len(p) < 1000 {
		c.text += string(p)
	}
	return len(p), nil
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// F73670: the export and import of a database held the whole dump in memory,
// several times over; a database larger than the free memory ended UWAS.
func TestDumpsDoNotGoThroughMemory(t *testing.T) {
	tmp := streamingFakes(t)
	h := New(&guardDeps{})
	for name, c := range map[string]struct {
		run func(http.ResponseWriter, *http.Request)
		n   int64 // bytes answered; 0 for an import
	}{
		"export":        {h.Export, streamedDumpSize},
		"docker export": {h.DockerExport, streamedDumpSize},
		"import":        {h.Import, 0},
		"docker import": {h.DockerImport, 0},
	} {
		req := httptest.NewRequest("POST", "/", io.LimitReader(zeroReader{}, streamedDumpSize))
		req.SetPathValue("name", "shop")
		req.SetPathValue("db", "shop")
		w := &countingResponse{header: http.Header{}, code: 200}
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		c.run(w, req)
		runtime.ReadMemStats(&after)
		if w.code != 200 || (c.n > 0 && w.n != c.n) {
			t.Fatalf("control: %s: %d, %d bytes %s", name, w.code, w.n, w.text)
		}
		if used := after.TotalAlloc - before.TotalAlloc; used > streamedDumpSize/3 {
			t.Errorf("%s of a %d MB dump allocated %d MB, want less than a third of it", name, streamedDumpSize>>20, used>>20)
		}
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("%s left %v in the temp directory", name, left)
		}
	}
}

// F73671: the admin server's WriteTimeout (five minutes) covers the dump and the
// download, so the export of a large database broke off.
func TestExportOutlastsTheWriteTimeout(t *testing.T) {
	streamingFakes(t)
	t.Setenv("FAKE_DUMP", "1000")
	h := New(&guardDeps{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /native/{name}", h.Export)
	mux.HandleFunc("GET /docker/{name}/{db}", h.DockerExport)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.WriteTimeout = 1500 * time.Millisecond
	srv.Start()
	defer srv.Close()
	get := func(path string) (int, error) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return len(b), err
	}
	for _, path := range []string{"/native/shop", "/docker/c1/shop"} {
		t.Setenv("FAKE_WAIT", "0")
		if n, err := get(path); n != 1000 || err != nil {
			t.Fatalf("control: %s: %d bytes, %v", path, n, err)
		}
		t.Setenv("FAKE_WAIT", "2")
		if n, err := get(path); n != 1000 || err != nil {
			t.Errorf("%s: %d bytes, %v; want the whole dump", path, n, err)
		}
	}
}

// A dump is checked for another target although only its lines are read, and a
// failed export is an error, not a download.
func TestStreamedDumpsKeepTheirChecks(t *testing.T) {
	streamingFakes(t)
	h := New(&guardDeps{})
	pad := "INSERT INTO t VALUES ('" + strings.Repeat("x", 200<<10) + "');\n"
	for _, dump := range []string{"USE `other`;\n", pad + "  CREATE DATABASE other;\n", pad + pad + "use other"} {
		for name, run := range map[string]http.HandlerFunc{"import": h.Import, "docker import": h.DockerImport} {
			req := httptest.NewRequest("POST", "/", strings.NewReader(dump))
			req.SetPathValue("name", "shop")
			req.SetPathValue("db", "shop")
			rec := httptest.NewRecorder()
			run(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "other") {
				t.Errorf("%s of %.20q: %d %s", name, dump[max(0, len(dump)-20):], rec.Code, rec.Body)
			}
		}
	}
	t.Setenv("FAKE_DUMP", "nonsense")
	for name, run := range map[string]http.HandlerFunc{"export": h.Export, "docker export": h.DockerExport} {
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("name", "shop")
		req.SetPathValue("db", "shop")
		rec := httptest.NewRecorder()
		run(rec, req)
		if rec.Code != 500 || !strings.Contains(rec.Body.String(), "nonsense") || rec.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s: %d %v %s, want a 500 with the client's reason", name, rec.Code, rec.Header(), rec.Body)
		}
	}
}
