package database

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// F73009: the client's output was trimmed as a whole, which also cut the tabs
// in front of the last line's empty cells. EXTRA is empty for most columns, so
// the last column of nearly every table was missing from the explorer.
func TestExploreColumnsKeepsLastColumnWithEmptyExtra(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want []string
	}{
		"control: last EXTRA set": {"title\ttext\tYES\t\tNULL\t\nid\tint\tNO\tPRI\tNULL\tauto_increment\n", []string{"title", "id"}},
		"last EXTRA empty":        {"id\tint\tNO\tPRI\tNULL\tauto_increment\ntitle\ttext\tYES\t\tNULL\t\n", []string{"id", "title"}},
		"no columns":              {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			stubClientOutput(t, tc.out)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.SetPathValue("db", "shopdb")
			r.SetPathValue("table", "posts")
			w := httptest.NewRecorder()
			New(readonlyTestDeps{}).ExploreColumns(w, r)
			var cols []map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &cols); err != nil {
				t.Fatalf("%v: %s", err, w.Body)
			}
			var got []string
			for _, c := range cols {
				got = append(got, c["name"])
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("columns = %v, want %v", got, tc.want)
			}
		})
	}
}

// The same trim dropped the last row's empty cells of a query result, and a row
// whose only cell is empty was not counted at all.
func TestExploreQueryKeepsEmptyCells(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want [][]string
	}{
		"control":             {"a\tb\n1\tx\n2\ty\n", [][]string{{"1", "x"}, {"2", "y"}}},
		"trailing empty cell": {"a\tb\tc\n1\tx\ty\n2\t\t\n", [][]string{{"1", "x", "y"}, {"2", "", ""}}},
		"single empty cells":  {"a\nx\n\n\n", [][]string{{"x"}, {""}, {""}}},
		"no output":           {"", [][]string{}},
	} {
		t.Run(name, func(t *testing.T) {
			stubClientOutput(t, tc.out)
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"sql":"SELECT * FROM t"}`))
			r.SetPathValue("db", "shopdb")
			w := httptest.NewRecorder()
			New(readonlyTestDeps{}).ExploreQuery(w, r)
			var resp struct {
				Rows  [][]string
				Count int
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("%v: %s", err, w.Body)
			}
			if !reflect.DeepEqual(resp.Rows, tc.want) || resp.Count != len(tc.want) {
				t.Errorf("rows = %q (count %d), want %q", resp.Rows, resp.Count, tc.want)
			}
		})
	}
}
