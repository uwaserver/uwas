package migrate

import "testing"

func TestPHPDefineLexicalF73893(t *testing.T) {

	out, n, bad := replacePHPDefines("define('DB_NAME', 'live');", "DB_NAME", "define('DB_NAME', 'new')")
	if out != "define('DB_NAME', 'new');" || n != 1 || bad {
		t.Fatal("control", out, n, bad)
	}

	src := "<?php\n$note = \"example define('DB_NAME', 'sample')\";\ndefine('DB_NAME', 'live');\n"
	got, n, bad := replacePHPDefines(src, "DB_NAME", "define('DB_NAME', 'new')")
	want := "<?php\n$note = \"example define('DB_NAME', 'sample')\";\ndefine('DB_NAME', 'new');\n"
	ok := got == want && n == 1 && !bad
	if !ok {
		t.Fatal("PHP lexical rewrite differs")
	}
}
func TestPHPDefineLexicalF73894(t *testing.T) {

	out, n, bad := replacePHPDefines("define('DB_NAME', 'live');", "DB_NAME", "define('DB_NAME', 'new')")
	if out != "define('DB_NAME', 'new');" || n != 1 || bad {
		t.Fatal("control", out, n, bad)
	}

	src := "<?php\ndefine('DB_NAME', /* generated ); note */ 'live');\n"
	got, n, bad := replacePHPDefines(src, "DB_NAME", "define('DB_NAME', 'new')")
	want := "<?php\ndefine('DB_NAME', 'new');\n"
	ok := got == want && n == 1 && !bad
	if !ok {
		t.Fatal("PHP lexical rewrite differs")
	}
}
