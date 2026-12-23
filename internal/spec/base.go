package spec

import "strings"

// The bases a sandbox image is built on (ADR-0035): the distribution inside
// the sandbox. A base decides which programs run there - Alpine's C library is
// musl, Wolfi's is glibc - and nothing about what the agent may do.
const (
	BaseAlpine = "alpine" // the default; never written into a file
	BaseWolfi  = "wolfi"
)

// Bases are the bases a harness may name, the default first.
var Bases = []string{BaseAlpine, BaseWolfi}

// plannedBases are named in ADR-0035 and not built yet: whoever asks for one
// hears that, not that the name is unknown.
var plannedBases = []string{"debian", "busybox"}

// ImageFor is the image an agent program runs in on a base: the image's own
// name on the default base, which every runner has, and the base appended on
// any other. This is the only place that knows how the two are put together.
func ImageFor(image, base string) string {
	if base == "" || base == BaseAlpine {
		return image
	}
	return image + "-" + base
}

// SplitImage undoes ImageFor: the agent program's image and the base it is
// built on.
func SplitImage(name string) (image, base string) {
	for _, b := range Bases {
		if b == BaseAlpine {
			continue
		}
		if image, ok := strings.CutSuffix(name, "-"+b); ok && image != "" {
			return image, b
		}
	}
	return name, BaseAlpine
}

// ImageName is the image the sandbox boots: the one that was named, on the
// base that was named.
func (s Sandbox) ImageName() string { return ImageFor(s.Image, s.Base) }

// BaseWords says a base to a person: its name and the C library in it.
func BaseWords(base string) string {
	if base == BaseWolfi {
		return "Wolfi, glibc"
	}
	return "Alpine, musl"
}
