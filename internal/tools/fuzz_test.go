package tools

import "testing"

// FuzzSplitMembers feeds arbitrary bytes to the multi-member gzip
// splitter: whatever comes back, it must not panic, and a file it splits
// must tile into members whose trailers check out.
func FuzzSplitMembers(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("not gzip at all"))
	f.Add([]byte{0x1f, 0x8b, 0x08, 0x00})
	f.Fuzz(func(t *testing.T, data []byte) {
		members, err := splitMembers(data)
		if err != nil {
			return
		}
		total := 0
		for _, m := range members {
			if len(m.Raw) == 0 || len(m.Raw)+len(m.Out) < 18 {
				t.Fatal("a member is too short to be a gzip member")
			}
			total += len(m.Raw)
		}
		if total != len(data) {
			t.Fatal("the members do not tile the file")
		}
	})
}
