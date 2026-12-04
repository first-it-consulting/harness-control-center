package control

import (
	"slices"
	"testing"
)

func TestSwitchedConnections(t *testing.T) {
	cat := func(ps ...Provider) *Catalog { return &Catalog{Providers: ps} }
	on := func(n string) Provider { return Provider{Name: n} }
	off := func(n string) Provider { return Provider{Name: n, Disabled: true} }

	for _, c := range []struct {
		name          string
		before, after *Catalog
		off, on       []string
	}{
		{"nothing changes", cat(on("a"), off("b")), cat(on("a"), off("b")), nil, nil},
		{"switched off", cat(on("a")), cat(off("a")), []string{"a"}, nil},
		{"switched on", cat(off("a")), cat(on("a")), nil, []string{"a"}},
		{"added switched off", cat(), cat(off("n")), []string{"n"}, nil},
		{"added on", cat(), cat(on("n")), nil, nil},
		{"removed while off", cat(off("a")), cat(), nil, nil},
		{"no catalog before", nil, cat(off("a"), on("b")), []string{"a"}, nil},
	} {
		gotOff, gotOn := switchedConnections(c.before, c.after)
		if !slices.Equal(gotOff, c.off) || !slices.Equal(gotOn, c.on) {
			t.Errorf("%s: off %v on %v, want %v %v", c.name, gotOff, gotOn, c.off, c.on)
		}
	}
}
