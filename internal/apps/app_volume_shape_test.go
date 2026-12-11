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
		if err := ValidateVolumeShapes([]string{v}); err == nil {
			t.Errorf("ValidateVolumeShapes accepted %q", v)
		}
	}
	good := []string{
		"data:/data",
		"uptime-kuma-data:/app/data",
		"app_1.cache:/var/cache/app:ro",
		"db:/var/lib/db:rw",
		"xy:/srv:ro,nocopy",
		"cache:/var/cache:cached",
	}
	for _, v := range good {
		if err := ValidateVolumeShapes([]string{v}); err != nil {
			t.Errorf("ValidateVolumeShapes rejected %q: %v", v, err)
		}
	}
}

// An app saved before the shape check must still load: Store.Load skips apps
// that fail Validate, so the shape check is not part of it.
func TestValidateKeepsLegacyVolumeEntries(t *testing.T) {
	a := &App{Name: "legacy", Runtime: RuntimeDocker, Docker: DockerSpec{Image: "img", ContainerPort: 80, Volumes: []string{"data"}}}
	if err := a.Validate(); err != nil {
		t.Fatalf("Validate refused a stored legacy volume: %v", err)
	}
	a.Docker.Volumes = []string{"/etc:/data"}
	if err := a.Validate(); err == nil {
		t.Fatal("Validate accepted a host mount")
	}
}
