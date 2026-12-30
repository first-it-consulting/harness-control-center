package control

import "strings"

// harnessNamed is okHarness with another name and description. It lives in
// its own file because tests without the unix build tag use it, and the
// file that first carried it is unix-only.
func harnessNamed(name, desc string) string {
	return strings.Replace(okHarness, "{name: hello, description: says hello}",
		"{name: "+name+", description: "+desc+"}", 1)
}
