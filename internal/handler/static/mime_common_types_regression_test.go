package static

import "testing"

// F73666: common types were missing, and with "nosniff" on every response a
// browser downloads such a file or refuses to play it.
func TestMIMECommonTypes(t *testing.T) {
	m := NewMIMERegistry(nil)
	for name, want := range map[string]string{
		"a.mp4": "video/mp4", "a.unknown": "application/octet-stream",
		"a.xhtml": "application/xhtml+xml", "live.m3u8": "application/vnd.apple.mpegurl", "live.mpd": "application/dash+xml",
		"seg.ts": "video/mp2t", "sub.VTT": "text/vtt; charset=utf-8", "photo.jfif": "image/jpeg", "old.mpg": "video/mpeg",
		"a.3gp": "video/3gpp", "a.weba": "audio/webm", "a.oga": "audio/ogg", "book.epub": "application/epub+zip",
		"app.apk": "application/vnd.android.package-archive", "map.geojson": "application/geo+json",
		"map.kml": "application/vnd.google-earth.kml+xml", "a.jsonld": "application/ld+json", "slides.odp": "application/vnd.oasis.opendocument.presentation",
		"doc.rtf": "application/rtf", "a.tgz": "application/gzip", "card.vcf": "text/vcard; charset=utf-8", "m.glb": "model/gltf-binary",
		"cursor.cur": "image/x-icon", "lib.cjs": "application/javascript; charset=utf-8",
	} {
		if got := m.Lookup(name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}
