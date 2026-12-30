package activity

import "strings"

// The sentences a person reads. Every request that changes something has words
// of its own, done and not done; a test in internal/control fails when a route
// is registered without them. What only reads has none: it is routine, and says
// its address.

// words are one act: Done after it worked ("Saved an agent"), Try after it did
// not ("save an agent").
type words struct{ Done, Try string }

var requestWords = map[string]words{
	"POST /api/runs": {"Started a run", "start a run"},
	"POST /api/runners/{runner}/jobs/{id}/cancel":         {"Stopped a run", "stop a run"},
	"POST /api/runners/{runner}/jobs/{id}/end":            {"Ended a session", "end a session"},
	"POST /api/runners/{runner}/jobs/{id}/messages":       {"Sent a message to an agent", "send a message to an agent"},
	"POST /api/runners/{runner}/jobs/{id}/revoke-approve": {"Took a supervisor's right to approve away", "take a supervisor's right to approve away"},
	"POST /api/runners/{runner}/jobs/{id}/download":       {"Downloaded a run's artifacts", "download a run's artifacts"},
	"POST /api/runners/{runner}/approvals/{id}":           {"Answered an approval", "answer an approval"},
	"POST /api/runners/{runner}/schedules/{id}/{action}":  {"Paused, resumed or started a schedule", "change a schedule"},
	"DELETE /api/runners/{runner}/schedules/{id}":         {"Deleted a schedule", "delete a schedule"},
	"POST /api/kill":                                             {"Stop all: stopped every runner", "stop every runner"},
	"POST /api/resume":                                           {"Resume all: every runner accepts jobs again", "let every runner accept jobs again"},
	"POST /api/runners/{runner}/kill":                            {"Stopped everything on a runner", "stop everything on a runner"},
	"POST /api/runners/{runner}/resume":                          {"Let a runner accept jobs again", "let a runner accept jobs again"},
	"POST /api/runners":                                          {"Added a runner", "add a runner"},
	"PUT /api/runners/{runner}":                                  {"Changed how a runner is reached", "change how a runner is reached"},
	"DELETE /api/runners/{runner}":                               {"Removed a runner from the list", "remove a runner from the list"},
	"POST /api/runners/{runner}/install":                         {"Started an install or update of a runner", "install or update a runner"},
	"PUT /api/runners/{runner}/settings":                         {"Changed a runner's settings", "change a runner's settings"},
	"PUT /api/runners/{runner}/credentials/{name}":               {"Stored a secret on a runner", "store a secret on a runner"},
	"DELETE /api/runners/{runner}/credentials/{name}":            {"Removed a secret from a runner", "remove a secret from a runner"},
	"DELETE /api/runners/{runner}/images/{image}/kept/{version}": {"Deleted an older version of a harness", "delete an older version of a harness"},
	"DELETE /api/runners/{runner}/images/{image}":                {"Removed a base from a runner", "remove a base from a runner"},
	"PUT /api/harnesses":                                         {"Saved an agent", "save an agent"},
	"DELETE /api/harnesses/{name}":                               {"Deleted an agent", "delete an agent"},
	"PUT /api/harness-catalog/{name}":                            {"Changed a harness's defaults", "change a harness's defaults"},
	"POST /api/harness-catalog/{name}/update":                    {"Started an update of a harness", "update a harness"},
	"PUT /api/credentials/{name}":                                {"Stored a secret", "store a secret"},
	"DELETE /api/credentials/{name}":                             {"Deleted a secret", "delete a secret"},
	"POST /api/credentials/{name}/copy":                          {"Copied a secret to a runner", "copy a secret to a runner"},
	"PUT /api/variables/{name}":                                  {"Saved a variable", "save a variable"},
	"DELETE /api/variables/{name}":                               {"Deleted a variable", "delete a variable"},
	"PUT /api/sets/{name}":                                       {"Saved a set", "save a set"},
	"DELETE /api/sets/{name}":                                    {"Deleted a set", "delete a set"},
	"PUT /api/mcp-servers/{name}":                                {"Saved an MCP server", "save an MCP server"},
	"DELETE /api/mcp-servers/{name}":                             {"Deleted an MCP server", "delete an MCP server"},
	"POST /api/mcp-servers/import":                               {"Imported MCP servers", "import MCP servers"},
	"POST /api/mcp-servers/{name}/test":                          {"Tested an MCP server", "test an MCP server"},
	"PUT /api/policies":                                          {"Saved the network policies", "save the network policies"},
	"PUT /api/providers":                                         {"Saved the model connections", "save the model connections"},
	"POST /api/providers/test":                                   {"Tested a model connection", "test a model connection"},
	"PUT /api/account":                                           {"Changed your name", "change your name"},
	"PUT /api/preferences":                                       {"Changed the preferences", "change the preferences"},
	"POST /api/password":                                         {"Changed the password", "change the password"},
	"POST /api/signin":                                           {"Signed in", "sign in"},
	"POST /api/signout":                                          {"Signed out", "sign out"},
	"POST /api/signout-all":                                      {"Signed every browser out", "sign every browser out"},
	"POST /api/logout":                                           {"Signed out", "sign out"},
	"DELETE /api/sessions/{id}":                                  {"Signed a browser out", "sign a browser out"},
	"POST /api/service":                                          {"Changed whether hcc starts with this computer", "change whether hcc starts with this computer"},
	"PUT /api/remote":                                            {"Changed the remote access", "change the remote access"},
	"POST /api/remote/paircode":                                  {"Showed a pairing code", "show a pairing code"},
	"POST /api/pair":                                             {"Paired a device", "pair a device"},
	"DELETE /api/devices/{name}":                                 {"Removed a device", "remove a device"},
	"POST /api/local/register":                                   {"Added this computer's runner to the list", "add this computer's runner to the list"},
	"POST /api/local/setup":                                      {"Started the setup of the runner on this computer", "set up the runner on this computer"},
	"POST /api/local/stop":                                       {"Stopped the runner on this computer", "stop the runner on this computer"},
}

// readingPosts are POSTs that change nothing: they carry a document too large
// for an address and answer a question about it. The words are for one that
// did not work.
var readingPosts = map[string]string{
	"POST /api/check":                   "check an agent",
	"POST /api/harness/decode":          "read an agent's file",
	"POST /api/harness/encode":          "write an agent's file",
	"POST /api/harness/defaults":        "fill in an agent's defaults",
	"POST /api/providers/{name}/models": "list the models of a connection",
}

// callWords say what a runner was asked to do, by method and route: "Asked mac
// to start a run: done in 80 ms."
var callWords = map[string]string{
	"POST /v1/jobs":                            "start a run",
	"POST /v1/jobs/{id}/cancel":                "stop a run",
	"POST /v1/jobs/{id}/end":                   "end a session",
	"POST /v1/jobs/{id}/messages":              "pass a message on",
	"POST /v1/jobs/{id}/revoke-approve":        "take the right to approve away",
	"POST /v1/mcp/probe":                       "test an MCP server",
	"POST /v1/schedules":                       "add a schedule",
	"POST /v1/schedules/{id}/{action}":         "change a schedule",
	"POST /v1/schedules/{id}/pause":            "pause a schedule",
	"POST /v1/schedules/{id}/resume":           "resume a schedule",
	"DELETE /v1/schedules/{id}":                "delete a schedule",
	"POST /v1/approvals/{id}":                  "answer an approval",
	"POST /v1/harness-update":                  "update a harness",
	"DELETE /v1/images/{image}/kept/{version}": "delete an older version of a harness",
	"DELETE /v1/images/{image}":                "remove a base",
	"POST /v1/images/{image}/hold":             "hold new jobs for an update",
	"DELETE /v1/images/{image}/hold":           "let held jobs go on",
	"POST /v1/kill":                            "stop everything",
	"POST /v1/resume":                          "accept jobs again",
	"POST /v1/plugins":                         "install a plugin",
	"DELETE /v1/plugins/{name}":                "remove a plugin",
	"PUT /v1/pricing":                          "take new model prices",
}

// HasWords says whether a request route needs no more: it has a sentence, or it
// only reads. A test asks it for every route the Control Center registers.
func HasWords(pattern string) bool {
	_, ok := requestWords[pattern]
	return ok || reads(pattern)
}

// CallHasWords is HasWords for a call to a runner.
func CallHasWords(method string, route Route) bool {
	_, ok := callWords[method+" "+string(route)]
	return ok || reads(method+" "+string(route))
}

// reads says whether a method and route change nothing.
func reads(pattern string) bool {
	return strings.HasPrefix(pattern, "GET ") || strings.HasPrefix(pattern, "HEAD ") || readingPosts[pattern] != ""
}

// pathOf is a mux pattern without its method: the method is a field of its own.
func pathOf(route Route) string {
	if method, path, ok := strings.Cut(string(route), " "); ok && Method(method) == method {
		return path
	}
	return string(route)
}

// requestSentence says a request. about names what it was about ("demo on
// mac"), "" when nothing safe is known.
func requestSentence(method string, route Route, status int, about string) string {
	if about != "" {
		about = ": " + about
	}
	path := pathOf(route)
	if path == UnknownRoute { // refused before it reached a route, or there is none
		if status < 400 {
			return "Answered a request to an address without a name."
		}
		return "Refused a request (" + refusal(status) + ")."
	}
	if w, ok := requestWords[method+" "+path]; ok {
		if status < 400 {
			return w.Done + about + "."
		}
		return "Could not " + w.Try + about + " (" + refusal(status) + ")."
	}
	what := "read " + path
	if w := readingPosts[method+" "+path]; w != "" {
		what = w
	} else if !reads(method + " " + path) {
		what = method + " " + path
	}
	if status < 400 {
		return strings.ToUpper(what[:1]) + what[1:] + "."
	}
	return "Could not " + what + " (" + refusal(status) + ")."
}

// UnknownRoute stands for the address of a request that reached no route: what
// the client typed is never written down.
const UnknownRoute = "unknown route"

// refusal is a status code in words, for the ones a person meets.
func refusal(status int) string {
	switch {
	case status == 401:
		return "not signed in"
	case status == 403:
		return "not allowed"
	case status == 404:
		return "not found"
	case status == 409:
		return "refused as things stand"
	case status == 400 || status == 415 || status == 422:
		return "not valid"
	case status == 429:
		return "too many attempts"
	case status == 502 || status == 504:
		return "the other side did not answer"
	case status >= 500:
		return "an error in the Control Center"
	}
	return "refused"
}

// errWords is an ErrKind in words.
func errWords(kind ErrKind) string {
	switch kind {
	case Unreachable:
		return "it cannot be reached"
	case Timeout:
		return "it did not answer in time"
	case Refused:
		return "it refused"
	case HTTP5xx:
		return "it had an error"
	}
	return string(kind)
}

// callWhat is what a runner was asked to do.
func callWhat(method string, route Route) string {
	if w, ok := callWords[method+" "+string(route)]; ok {
		return w
	}
	if reads(method + " " + string(route)) {
		return "read " + string(route)
	}
	return method + " " + string(route)
}
