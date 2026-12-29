package backup

import (
	"bytes"
	"io"
	"os"

	"github.com/uwaserver/uwas/internal/logger"
)

// Dumps go through files; these let tests hand over and look at their bytes.

func testDumpBytes(dump func(*os.File) error) ([]byte, error) {
	f, err := os.CreateTemp("", "uwas-test-dump-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	if err := dump(f); err != nil {
		var reduced *reducedDumpError
		if !asReduced(err, &reduced) {
			return nil, err
		}
		b, _ := os.ReadFile(f.Name())
		return b, err
	}
	return os.ReadFile(f.Name())
}

func asReduced(err error, target **reducedDumpError) bool {
	r, ok := err.(*reducedDumpError)
	*target = r
	return ok
}

func testDumpAll() ([]byte, error) { return testDumpBytes(dumpAllDatabasesReal) }

func testDumpOne(name string) ([]byte, error) {
	return testDumpBytes(func(f *os.File) error { return dumpDatabaseReal(name, f) })
}

func testDumpAllHook(fn func() ([]byte, error)) func(*os.File) error {
	return func(out *os.File) error {
		b, err := fn()
		if _, werr := out.Write(b); werr != nil {
			return werr
		}
		return err
	}
}

func testDumpHook(fn func(string) ([]byte, error)) func(string, *os.File) error {
	return func(name string, out *os.File) error {
		return testDumpAllHook(func() ([]byte, error) { return fn(name) })(out)
	}
}

func testImport(data []byte, log *logger.Logger) error {
	return importDatabaseDumpReal(bytes.NewReader(data), log)
}

func testImportHook(fn func([]byte, *logger.Logger) error) func(io.Reader, *logger.Logger) error {
	return func(r io.Reader, log *logger.Logger) error {
		b, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		return fn(b, log)
	}
}
