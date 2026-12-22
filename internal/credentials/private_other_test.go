//go:build !unix

package credentials

import (
	"strings"
	"testing"
)

// The refusal names every platform the store works on: the unix build
// carries Linux and macOS, so only Windows is turned away, and the message
// must say so instead of claiming Linux alone.
func TestCheckPrivateNamesEverySupportedPlatform(t *testing.T) {
	err := checkPrivate("anything")
	if err == nil {
		t.Fatal("a platform outside unix accepted a credential")
	}
	if !strings.Contains(err.Error(), "Linux and macOS") {
		t.Fatalf("the refusal is %q, which does not name both platforms", err)
	}
}