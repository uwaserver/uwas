package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F72829: setting WP_HOME/WP_SITEURL removed everything from "define(" to the
// end of the line. A commented define took the next statement into its comment,
// and a guarded one lost its closing brace or the value on its next line.
func TestUpdateWPConfigURLsLeavesSurroundingCodeIntact(t *testing.T) {
	const tail = "$table_prefix = 'shop_';\nrequire_once ABSPATH . 'wp-settings.php';\n"
	const set = "define('WP_HOME', 'https://staging.example.com');\ndefine('WP_SITEURL', 'https://staging.example.com');\n\n"
	want := func(head string) string {
		return "<?php\n" + head + "$table_prefix = 'shop_';\n" + set + "require_once ABSPATH . 'wp-settings.php';\n"
	}
	cases := map[string]struct{ in, out string }{
		"plain":             {"define('WP_HOME', 'https://prod.com');\n", ""},
		"line comment":      {"// define('WP_HOME', 'https://prod.com');\n", "// define('WP_HOME', 'https://prod.com');\n"},
		"hash comment":      {"# define('WP_SITEURL', 'https://prod.com');\n", "# define('WP_SITEURL', 'https://prod.com');\n"},
		"block comment":     {"/* define('WP_HOME', 'https://prod.com'); */\n", "/* define('WP_HOME', 'https://prod.com'); */\n"},
		"braced guard":      {"if (!defined('WP_HOME')) { define('WP_HOME', 'https://prod.com'); }\n", "if (!defined('WP_HOME')) { true; }\n"},
		"two-line guard":    {"if (!defined('WP_HOME'))\n    define('WP_HOME', 'https://prod.com');\n", "if (!defined('WP_HOME'))\n    true;\n"},
		"or guard":          {"defined('WP_HOME') || define('WP_HOME', 'https://prod.com');\n", "defined('WP_HOME') || true;\n"},
		"multi-line call":   {"define(\n  'WP_HOME',\n  'https://prod.com'\n);\n", ""},
		"expression":        {"define('WP_HOME', 'https://' . $_SERVER['HTTP_HOST'] . '/');\n", ""},
		"same line":         {"define('WP_HOME', 'https://prod.com'); define('WP_DEBUG', false);\n", "true; define('WP_DEBUG', false);\n"},
		"commented require": {"// require_once ABSPATH . 'old.php';\n", "// require_once ABSPATH . 'old.php';\n"},
	}
	for name, tc := range cases {
		out, _ := runWPURLs(t, "<?php\n"+tc.in+tail)
		if out != want(tc.out) {
			t.Errorf("%s:\n got: %q\nwant: %q", name, out, want(tc.out))
		}
	}
}

// F72830: a DB define the rewrite did not recognise ("define (", an expression,
// a second branch) kept the source's credentials, and the clone ran against the
// production database while reporting success.
func TestUpdateWPConfigDBRewritesEveryActiveDefine(t *testing.T) {
	for name, line := range map[string]string{
		"space before paren": "define ('DB_NAME', 'prod');",
		"upper case":         "DEFINE('DB_NAME', 'prod');",
		"newlines":           "define(\n  'DB_NAME',\n  'prod'\n);",
		"expression":         "define( 'DB_NAME', getenv_docker('WORDPRESS_DB_NAME', 'prod') );",
		"concatenation":      "define('DB_NAME', 'prod' . '_main');",
		"both branches":      "if ($dev) { define('DB_NAME', 'prod1'); } else { define('DB_NAME', 'prod2'); }",
		"braceless branches": "if ($dev) define('DB_NAME', 'prod1'); else define('DB_NAME', 'prod2');",
	} {
		p := filepath.Join(t.TempDir(), "wp-config.php")
		if err := os.WriteFile(p, []byte("<?php\n"+line+"\n$table_prefix = 'wp_';\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var log strings.Builder
		err := updateWPConfigDB(p, "staging", "u", "p", &log)
		b, _ := os.ReadFile(p)
		out := string(b)
		if err != nil || strings.Contains(out, "prod") || !strings.Contains(out, "define('DB_NAME', 'staging')") ||
			!strings.Contains(out, "\n$table_prefix = 'wp_';\n") || strings.Contains(out, ";;") {
			t.Errorf("%s: err=%v\n%s", name, err, out)
		}
	}
}

// What cannot be rewritten must be reported, not logged as updated only.
func TestUpdateWPConfigDBReportsUnsetDatabase(t *testing.T) {
	for name, in := range map[string]string{
		"defined elsewhere": "<?php\nrequire __DIR__ . '/db-credentials.php';\n",
		"commented only":    "<?php\n// define('DB_NAME', 'prod');\n",
		"unterminated":      "<?php\ndefine('DB_NAME', 'prod'\n",
	} {
		p := filepath.Join(t.TempDir(), "wp-config.php")
		if err := os.WriteFile(p, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		var log strings.Builder
		if err := updateWPConfigDB(p, "staging", "u", "p", &log); err == nil || !strings.Contains(err.Error(), "DB_NAME") {
			t.Errorf("%s: err = %v, want one naming DB_NAME", name, err)
		}
		if b, _ := os.ReadFile(p); string(b) != in {
			t.Errorf("%s: file changed:\n%s", name, b)
		}
	}
}
