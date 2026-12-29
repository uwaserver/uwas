package files

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F73801 (found as F72970): the editor sends text as JSON, which cannot carry
// the bytes of a Windows-1254 file. Saving one replaced every Turkish letter.
func TestNonUTF8FileIsNotCorrupted(t *testing.T) {
	root := t.TempDir()
	h := New(uploadCleanupDeps{root: root})
	const legacy = "\xdeifre de\xf0i\xfeti" // "Şifre değişti" in Windows-1254
	for name, data := range map[string]string{"utf8.php": "Şifre değişti", "legacy.php": legacy, "mark.txt": "a \ufffd b"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type answer struct {
		Content  string `json:"content"`
		ReadOnly string `json:"read_only"`
	}
	open := func(name string) (a answer) {
		r := httptest.NewRequest("GET", "/?path="+name, nil)
		r.SetPathValue("domain", "example.com")
		w := httptest.NewRecorder()
		h.Read(w, r)
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != 200 {
			t.Fatalf("%s: %d %s %v", name, w.Code, w.Body, err)
		}
		return a
	}
	save := func(name, content string) (int, string) {
		body, err := json.Marshal(map[string]string{"path": name, "content": content})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PUT", "/", strings.NewReader(string(body)))
		r.SetPathValue("domain", "example.com")
		w := httptest.NewRecorder()
		h.Write(w, r)
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return w.Code, string(data)
	}

	for name, want := range map[string]string{"utf8.php": "Şifre değişti!", "mark.txt": "a \ufffd b!"} {
		a := open(name)
		if code, data := save(name, a.Content+"!"); a.ReadOnly != "" || code != 200 || data != want {
			t.Fatalf("control: %s: read_only %q, %d, %q", name, a.ReadOnly, code, data)
		}
	}
	a := open("legacy.php")
	if !strings.Contains(a.ReadOnly, "UTF-8") {
		t.Errorf("legacy.php opens without a word: read_only %q", a.ReadOnly)
	}
	// Also from a client that does not know read_only.
	if code, data := save("legacy.php", a.Content+"!"); code != 409 || data != legacy {
		t.Errorf("saving what was opened: %d, file %q", code, data)
	}
	// Replacing it with whole text, such as a converted copy, loses nothing.
	if code, data := save("legacy.php", "Şifre değişti"); code != 200 || data != "Şifre değişti" {
		t.Errorf("saving converted text: %d, file %q", code, data)
	}
}
