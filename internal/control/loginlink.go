package control

import (
	"path/filepath"

	"github.com/first-it-consulting/harness-control-center/internal/launchd"
)

// LoginLinkPath is the file that holds the current login link, in the
// config dir. The link signs anyone who reads it straight in, so the
// file is 0600 and the link goes nowhere else: not to stdout (launchd
// redirects that into the log), not to the log. "hcc control open" is
// the way to get it.
func LoginLinkPath(dir string) string { return filepath.Join(dir, "login-link") }

// WriteLoginLink replaces the file atomically: an old token never
// outlives the start that replaced it.
func WriteLoginLink(dir, url string) error {
	return launchd.WriteFileAtomic(LoginLinkPath(dir), []byte(url), 0o600)
}
