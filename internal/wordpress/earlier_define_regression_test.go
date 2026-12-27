package wordpress

import (
	"errors"
	"regexp"
	"testing"
)

const wpSettingsLine = "\nrequire_once ABSPATH . 'wp-settings.php';\n"

// F73256: PHP keeps the first define of a constant. One that UWAS cannot
// replace (inside a condition, or taken from the environment as in the official
// Docker image) stayed above the new one, so the change was reported as done
// without any effect.
func TestWPConfigChangeIsNotReportedWhenAnEarlierDefineWins(t *testing.T) {
	yes, no := true, false
	apply := func(cfg string, name string, on bool) (string, error) {
		root := seedWPConfig(t, "<?php\n"+cfg+wpSettingsLine)
		var err error
		if name == "WP_DEBUG" {
			err = SetDebugMode(root, on)
		} else {
			v := &no
			if on {
				v = &yes
			}
			_, err = Harden(root, HardenOptions{DisableFileEdit: v})
		}
		return readWPConfig(t, root), err
	}
	for _, name := range []string{"WP_DEBUG", "DISALLOW_FILE_EDIT"} {
		live := regexp.MustCompile(`\bdefine\( ?'` + name + `'`)
		plain := "define( '" + name + "', false );"
		if out, err := apply(plain, name, true); err != nil || !containsDefineTrue(out, name) {
			t.Fatalf("control %s: %v\n%s", name, err, out)
		}
		t.Log("CONTROL OK")
		for _, c := range []struct {
			cfg    string
			on, ok bool
		}{
			{"if ( ! defined( '" + name + "' ) ) { define( '" + name + "', false ); }", true, false},
			{"defined('" + name + "') || define('" + name + "', true);", false, false},
			{"define( '" + name + "', !!getenv('X') );", true, false},
			{"define( '" + name + "', !!getenv('X') );", false, false},
			// Already what was asked for: nothing to add, or PHP warns
			// "already defined" on every request.
			{"if ( ! defined( '" + name + "' ) ) { define( '" + name + "', true ); }", true, true},
			{"// define( '" + name + "', getenv('X') );", true, true},
		} {
			out, err := apply(c.cfg, name, c.on)
			if c.ok {
				if err != nil || len(live.FindAllString(stripPHPComments(out), -1)) != 1 {
					t.Errorf("%s -> %v\nEXPECTED: one live define, no error\nACTUAL: %v\n%s\nPROBLEM CONFIRMED", c.cfg, c.on, err, out)
				}
				continue
			}
			if !errors.Is(err, errDefinedElsewhere) || out != "<?php\n"+c.cfg+wpSettingsLine {
				t.Errorf("%s -> %v\nEXPECTED: an error, file unchanged\nACTUAL: %v\n%s\nPROBLEM CONFIRMED", c.cfg, c.on, err, out)
			}
		}
	}
}
