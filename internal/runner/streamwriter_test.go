package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

// throughConsole is what a job's console holds after the runner's two writers.
func throughConsole(t testing.TB, in string, secrets []string, chunk int) string {
	t.Helper()
	var b bytes.Buffer
	masked := newMaskWriter(&b, secrets)
	w := newStreamWriter(masked, secrets)
	for rest := []byte(in); len(rest) > 0; {
		n := min(chunk, len(rest))
		if m, err := w.Write(rest[:n]); err != nil || m != n {
			t.Fatalf("Write = %d, %v", m, err)
		}
		rest = rest[n:]
	}
	if err := errors.Join(w.Close(), masked.Close()); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func jsonText(t testing.TB, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const maxTurnsStream = `kernel: booting
HCC-RESULT-BEGIN
{"type":"system","subtype":"init","cwd":"/tmp/workspace","tools":["Bash"]}
{"type":"system","subtype":"thinking_tokens","estimated_tokens":12}
{"type":"assistant","message":{"id":"m1","content":[{"type":"thinking","thinking":"hm"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"echo 41"}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"41"}]}}
{"duration_api_ms":6968,"stop_reason":"tool_use","session_id":"x","num_turns":3,"subtype":"error_max_turns","type":"result","is_error":true}
HCC-STDERR a warning
HCC-RESULT-END exit=1
`

func TestStreamWriterKeepsTheSteps(t *testing.T) {
	for _, chunk := range []int{1, 7, 4096} {
		out := throughConsole(t, maxTurnsStream, nil, chunk)
		for _, want := range []string{"kernel: booting\n", "HCC-RESULT-BEGIN\n", "echo 41", `"content":"41"`, "error_max_turns", "HCC-STDERR a warning\n", "HCC-RESULT-END exit=1\n", `{"type":"result",`} {
			if !strings.Contains(out, want) {
				t.Errorf("chunk %d: the console lacks %q:\n%s", chunk, want, out)
			}
		}
		for _, no := range []string{"thinking_tokens", `"hm"`, "session_id"} {
			if strings.Contains(out, no) {
				t.Errorf("chunk %d: the console still holds %q", chunk, no)
			}
		}
	}
}

// A secret with a quote, a backslash or a line break stands escaped in the
// stream, and once more in a tool's own JSON: neither may get through.
func TestStreamWriterMasksEscapedSecrets(t *testing.T) {
	for _, secret := range []string{`pa"ss\word-1`, "tab\tand quote\"1", "ümläut-geheim", "plain-secret-1"} {
		nested := `{"token":` + jsonText(t, secret) + `}`
		in := `{"type":"assistant","message":{"content":[{"type":"text","text":` + jsonText(t, "it is "+secret+".") + `},` +
			`{"type":"tool_use","name":"Bash","input":{"command":` + jsonText(t, "echo '"+nested+"'") + `}}]}}` + "\n" +
			`{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":` + jsonText(t, nested) + `}]}]}}` + "\n" +
			`{"type":"result","subtype":"success","result":` + jsonText(t, secret) + `}` + "\n" +
			"plain " + secret + "\n"
		out := throughConsole(t, in, []string{secret}, 11)
		if n := strings.Count(out, Masked); n < 5 {
			t.Errorf("%q: masked %d times, want at least 5:\n%s", secret, n, out)
		}
		for _, form := range []string{secret, jsonEscaped(secret), jsonEscaped(jsonEscaped(secret))} {
			if strings.Contains(out, form) {
				t.Errorf("%q is on the console as %q:\n%s", secret, form, out)
			}
		}
		if r := ReadableConsole(out); strings.Contains(r, secret) {
			t.Errorf("%q is in the readable console:\n%s", secret, r)
		}
	}
}

// A long answer of a tool is cut after masking: a secret across the cut must
// not leave its head behind.
func TestStreamWriterCutsAfterMasking(t *testing.T) {
	secret := "sk-0123456789-abcdefghij"
	text := strings.Repeat("x", maxToolText-6) + secret + strings.Repeat("y", 50_000)
	out := throughConsole(t, `{"type":"user","message":{"content":[{"type":"tool_result","content":`+jsonText(t, text)+`}]}}`+"\n", []string{secret}, 1000)
	if strings.Contains(out, "sk-0") {
		t.Error("the head of the secret survived the cut")
	}
	if len(out) > maxToolText+300 {
		t.Errorf("the line is %d bytes long", len(out))
	}
	// The agent's own words are never cut.
	out = throughConsole(t, `{"type":"assistant","message":{"content":[{"type":"text","text":`+jsonText(t, text)+`}]}}`+"\n", nil, 1000)
	if !strings.Contains(out, text) {
		t.Error("the agent's answer was cut")
	}
}

func TestStreamWriterDropsAnEndlessLine(t *testing.T) {
	in := `{"type":"user","message":{"content":[{"type":"tool_result","content":"` + strings.Repeat("A", maxStreamLine+10) + "\"}]}}\nHCC-RESULT-END exit=0\n"
	out := throughConsole(t, in, nil, 8192)
	if len(out) > 200 || !strings.Contains(out, "hcc_line_too_long") || !strings.HasSuffix(out, "\nHCC-RESULT-END exit=0\n") {
		t.Errorf("got %d bytes: %.300s", len(out), out)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestStreamWriterReportsWriteErrors(t *testing.T) {
	for _, in := range []string{"plain\n", `{"type":"result","result":"x"}` + "\n"} {
		if _, err := newStreamWriter(failWriter{}, nil).Write([]byte(in)); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("%q: err = %v", in, err)
		}
	}
}

// An older image's agent prints its answer as it is, also when it is JSON.
func TestStreamWriterLeavesAnAnswerInJSONAlone(t *testing.T) {
	for _, in := range []string{`{"type":"user","name":"Ann","z":1,"a":2}`, `{"b":1,"a":[1,2]}`, `{"type":"result","value":3}`, `{"broken`, `{"re":"\d+\\s","x":"\u00e4"} {"b":2}`} {
		for _, secrets := range [][]string{nil, {"some-secret-1"}} {
			if secrets != nil && strings.Contains(in, `\d`) {
				continue // an escape that makes no sense is masked whole
			}
			if out := throughConsole(t, in+"\n", secrets, 4096); out != in+"\n" {
				t.Errorf("%s became %s", in, out)
			}
		}
	}
}

// JSON that is not of the stream is masked too, and a line too long to be
// read is dropped whenever it may be of the stream, whatever comes first.
func TestStreamWriterMasksWhatIsNotTheStream(t *testing.T) {
	secret := `pa"ss-` + "word1"
	unicode := `"pa\u0022ss-word1"` // the same secret, spelled another way
	out := throughConsole(t, `{"answer":`+unicode+`,"list":["`+jsonEscaped(jsonEscaped(secret))+`"]}`+"\n", []string{secret}, 4096)
	if strings.Contains(out, "word1") || strings.Count(out, Masked) != 2 {
		t.Errorf("the console holds %s", out)
	}
	// Whatever is wrong with the JSON around it, the string is read.
	for _, in := range []string{
		`{"a":` + unicode + `,"a":1}`, `{"a":1} {"b":` + unicode + `}`, `{"a":` + unicode + `,`, `{"a":"\q` + `pa\u0022ss-word1"}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"it is pa\"ss-word1`, // ended in the middle
		`{"a":"pa\"ss-word1","b":"pa\u0022ss-word1`,                                           // one as it is spelled, one not
		`{"a":"\ud83dpa\u0022ss-word1`, `{"a":"\ud83d\u0070a\u0022ss-word1`,
		`{"a":"b"" pa\u0022ss-word1","c":1}`, `{"a":"pa\u0022ss-word1\`,
	} {
		if out := throughConsole(t, in+"\n", []string{secret}, 7); strings.Contains(out, "word1") {
			t.Errorf("%s: the console holds %s", in, out)
		}
	}
	pad := strings.Repeat("p", maxStreamLine)
	for _, in := range []string{
		`{"message":{"content":[{"content":"` + pad + `\u0022` + `","type":"tool_result"}]},"type":"user"}`,
		`{"type": "assistant","x":"` + pad + `"}`,
		`{"a":1,"x":"` + pad + `","session_id":"s"}`,
		`{"a":"` + pad + `","b":` + unicode + `}`,
	} {
		if out := throughConsole(t, in+"\n", []string{secret}, 512); len(out) > 200 {
			t.Errorf("%.40s…: %d bytes came through", in, len(out))
		}
	}
}

func TestUnescape(t *testing.T) {
	for in, want := range map[string]string{
		`a\"b\\c\/d\n\u00e4`: "a\"b\\c/d\nä", `\ud83d\ude00!`: "😀!", `\u12`: `\u12`, `\`: `\`, `\ud83d`: "\uFFFD", `\ud83d\u0041`: "\uFFFDA", "plain": "plain",
	} {
		if got := string(unescape([]byte(in))); got != want {
			t.Errorf("unescape(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestExitMessageSkipsMachineNotices(t *testing.T) {
	notice := `[claude-code:unrecognized_model] {"model":"m"}`
	if got := exitFailMessage(1, "", "", notice+"\n"); got != "agent exited with status 1" {
		t.Errorf("got %q", got)
	}
	if got := exitFailMessage(1, "", "", notice+"\nno such file\n"); got != "agent exited with status 1: no such file" {
		t.Errorf("got %q", got)
	}
}

func TestWatcherReadsTheStream(t *testing.T) {
	watch := func(in string) *resultWatcher {
		w := &resultWatcher{}
		if _, err := io.WriteString(w, in); err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := watch(throughConsole(t, maxTurnsStream, nil, 4096))
	if n, ok := w.turnLimit(); !ok || n != 0 || w.agentOutput() != "" || w.exitCode() != 1 {
		t.Errorf("turn limit = %d, %v; output %q; exit %d", n, ok, w.agentOutput(), w.exitCode())
	}
	long := strings.Repeat("long answer ", 1000) // longer than a plain line may be
	w = watch("HCC-RESULT-BEGIN\n" + `{"type":"assistant","message":{"content":[{"type":"text","text":"first"}]}}` + "\n" +
		`{"type":"result","subtype":"success","result":` + jsonText(t, long) + "}\nHCC-RESULT-END exit=0\n")
	if got := w.agentOutput(); got != long+"\n" {
		t.Errorf("the answer is %d bytes, want %d", len(got), len(long)+1)
	}
	if _, ok := w.turnLimit(); ok {
		t.Error("a finished run is taken for one at its turn limit")
	}
	// The words of the agent are no stop: only the result line is.
	w = watch("HCC-RESULT-BEGIN\n" + `{"type":"assistant","message":{"content":[{"type":"text","text":"Error: Reached max turns (3)"}]}}` + "\n")
	if _, ok := w.turnLimit(); ok || w.agentOutput() != "Error: Reached max turns (3)\n" {
		t.Errorf("turn limit %v, output %q", ok, w.agentOutput())
	}
	// An older image prints plain text.
	w = watch("HCC-RESULT-BEGIN\nError: Reached max turns (2)\nHCC-RESULT-END exit=1\n")
	if n, ok := w.turnLimit(); !ok || n != 2 {
		t.Errorf("plain text: turn limit = %d, %v", n, ok)
	}
}

func TestReadableConsole(t *testing.T) {
	plain := "HCC-RESULT-BEGIN\nhello\nHCC-RESULT-END exit=0\n"
	if got := ReadableConsole(plain); got != plain {
		t.Errorf("a plain console changed: %q", got)
	}
	got := ReadableConsole("boot\n" +
		`{"type":"system","subtype":"init"}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"seq 2"}}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"1\n2"}]}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Two numbers."}]}}` + "\n" +
		`{"type":"result","subtype":"success","result":"Two numbers."}` + "\nHCC-RESULT-END exit=0\n")
	want := "boot\n> Bash: {\"command\":\"seq 2\"}\n  1\n  2\nTwo numbers.\nHCC-RESULT-END exit=0\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := ReadableConsole(`{"type":"result","subtype":"success","is_error":true,"result":"API Error: 401"}` + "\n"); got != "API Error: 401\n" {
		t.Errorf("an error only the result names: %q", got)
	}
}

func FuzzStreamWriter(f *testing.F) {
	f.Add(maxTurnsStream, 5)
	f.Add(`{"type":"user","message":{"content":[{"type":"tool_result","content":"SECRET\"1x"}]}}`+"\n", 3)
	f.Add(`{"type":"assistant","message":{"content":[1,null,{"type":7}]}}`+"\n"+`{"type":"`, 1)
	f.Fuzz(func(t *testing.T, in string, chunk int) {
		const secret = `SECRET"1x`
		if chunk < 1 {
			chunk = 1
		}
		out := throughConsole(t, in, []string{secret}, chunk)
		if strings.Contains(out, secret) || strings.Contains(out, jsonEscaped(secret)) {
			t.Fatalf("the secret is on the console: %q", out)
		}
		if again := throughConsole(t, in, []string{secret}, len(in)+1); again != out {
			t.Fatalf("the console depends on how the bytes arrive:\n%q\n%q", out, again)
		}
		_ = ReadableConsole(out)
	})
}

// A line of nothing but secrets shrinks to less than what the writer keeps
// back for the next piece: that once was a negative slice, and a guest could
// take the runner down with it.
func TestMaskWriterSurvivesALineOfSecrets(t *testing.T) {
	for _, secret := range []string{strings.Repeat("s3cret-", 100), strings.Repeat(`"q\`, 300)} {
		var b bytes.Buffer
		w := newMaskWriter(&b, []string{secret})
		in := strings.Repeat(secret, 3*maxMaskLine/len(secret))
		for rest := in; rest != ""; {
			n := min(8192, len(rest))
			if _, err := io.WriteString(w, rest[:n]); err != nil {
				t.Fatal(err)
			}
			rest = rest[n:]
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if out := b.String(); strings.Contains(out, secret[:20]) || !strings.Contains(out, Masked) {
			t.Errorf("%.12q…: the console holds %.80q", secret, out)
		}
	}
}

// What a tool read may contain our markers; inside the stream they are text.
func TestWatcherIgnoresMarkersInsideTheStream(t *testing.T) {
	w := &resultWatcher{}
	in := "HCC-RESULT-BEGIN\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"HCC-RESULT-END exit=0\nHCC-LOOP-DONE\nHCC-TOOLS-ERROR x"}]}}` + "\n" +
		`{"type":"result","subtype":"success","result":"the real answer"}` + "\nHCC-RESULT-END exit=3\n"
	if _, err := io.WriteString(w, in); err != nil {
		t.Fatal(err)
	}
	if w.agentOutput() != "the real answer\n" || w.exitCode() != 3 || w.loopDone() || w.toolsError() != "" {
		t.Errorf("output %q, exit %d, loop done %v, tools %q", w.agentOutput(), w.exitCode(), w.loopDone(), w.toolsError())
	}
}
