package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The image build keeps the packages of the build before. When a newer one
// is fetched beside it, the newer one stays: the older one once did, so that a
// rebuild kept back the tools' fixes, and on Wolfi did not end at all.
func TestImageBuildKeepsTheNewestPackage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	script, err := os.ReadFile("../../hack/vz/build-in-container.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(script), "\nnewest_only() {\n")
	body, _, end := strings.Cut(rest, "\n}\n")
	if !ok || !end {
		t.Fatal("the build script has no newest_only")
	}
	for _, seeded := range []string{"r5", "r7"} {
		dir := t.TempDir()
		// apk's own compare, for the versions here. The names sort r5, r6, r7.
		setup := `set -eu
apk() { if [ "$3" = "$4" ]; then echo "="; elif [ "$(printf '%s\n%s\n' "$3" "$4" | sort | head -n 1)" = "$3" ]; then echo "<"; else echo ">"; fi; }
pack() { mkdir -p "$W/p"; printf 'pkgname = %s\npkgver = %s\n' "$1" "$2" >"$W/p/.PKGINFO"; tar -czf "$W/d/$1-$2.apk" -C "$W/p" .PKGINFO; }
mkdir "$W/d"
pack npm-12 "12.2.3-$SEEDED"; pack npm-12 12.2.3-r6; pack node-gyp 13.2.0-r1
newest_only() {
` + body + "\n}\nnewest_only \"$W/d\"\nls \"$W/d\"\n"
		cmd := exec.Command("sh", "-c", setup)
		cmd.Env = append(os.Environ(), "W="+filepath.ToSlash(dir), "SEEDED="+seeded)
		out, err := cmd.CombinedOutput()
		want := "node-gyp-13.2.0-r1.apk\nnpm-12-12.2.3-" + max(seeded, "r6") + ".apk\n"
		if err != nil || string(out) != want {
			t.Errorf("seeded %s: %v, kept\n%swant\n%s", seeded, err, out, want)
		}
	}
}
