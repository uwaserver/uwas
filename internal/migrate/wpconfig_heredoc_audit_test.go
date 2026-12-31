package migrate

import "testing"

func TestPHPDefineHeredocF73893(t *testing.T) {
	src := "<?php\n$note = <<<'DOC'\nOwner's manual\nDOC;\ndefine('DB_NAME', 'live');\n"
	calls, bad := findPHPDefines(src, "DB_NAME")
	if len(calls) != 1 || bad {
		t.Fatalf("expected one active define after nowdoc; got %d unterminated=%v", len(calls), bad)
	}
}
