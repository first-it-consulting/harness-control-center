package control

import "testing"

// FuzzRegistryPackument feeds arbitrary bytes to the packument parse. The
// parse decides what the Versions tab names as the newest release and its
// checksum, so a document that crashes it would take the Control Center
// down, and a release without a version or a checksum would put a half
// answer on the page.
func FuzzRegistryPackument(f *testing.F) {
	f.Add([]byte(packument))
	f.Add([]byte(`{"dist-tags":{}}`))
	f.Add([]byte(`{"dist-tags":{"latest":"1"},"versions":{"1":{"dist":{"integrity":"x"}}}}`))
	f.Add([]byte(``))
	f.Add([]byte("\x00\xfe\xff"))
	f.Fuzz(func(t *testing.T, b []byte) {
		rel, err := parseRegistryPackument(b)
		if err != nil {
			return
		}
		if rel.Version == "" || rel.Checksum == "" {
			t.Fatalf("a release without a version or a checksum: %+v", rel)
		}
	})
}