package apps

import "testing"

// Volumes are typed into the dashboard one per line (#137), so a malformed
// entry must be refused at save time with a clear message instead of
// failing later inside `docker run`.
func TestValidateVolumesRequiresNamedVolumeShape(t *testing.T) {
	bad := []string{
		"data",                // no container path: docker makes an anonymous volume
		"data:",               // empty container path
		":/data",              // empty volume name
		"data:relative/path",  // container path must be absolute
		"data:/data:bogus",    // unknown mount option
		"data:/data:ro:extra", // too many fields
		"my data:/data",       // not a valid docker volume name
		"-v:/data",            // option-looking name
	}
	for _, v := range bad {
		if err := ValidateVolumes([]string{v}); err == nil {
			t.Errorf("ValidateVolumes accepted %q", v)
		}
	}
	good := []string{
		"data:/data",
		"uptime-kuma-data:/app/data",
		"app_1.cache:/var/cache/app:ro",
		"db:/var/lib/db:rw",
		"xy:/srv:ro,nocopy",
	}
	for _, v := range good {
		if err := ValidateVolumes([]string{v}); err != nil {
			t.Errorf("ValidateVolumes rejected %q: %v", v, err)
		}
	}
}
