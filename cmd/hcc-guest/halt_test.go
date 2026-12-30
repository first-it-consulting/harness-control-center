package main

import (
	"bytes"
	"testing"
)

// Only the two words end a VM; nothing here may ever reach the kernel call.
func TestHaltRefusesAnythingElse(t *testing.T) {
	for _, args := range [][]string{{}, {"now"}, {"poweroff", "-f"}, {"-f"}, {""}} {
		var stderr bytes.Buffer
		if code := run(append([]string{"halt"}, args...), nil, nil, &stderr); code != 2 || stderr.Len() == 0 {
			t.Errorf("halt %q: exit %d, %q", args, code, stderr.String())
		}
	}
}
