package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// The supervisor's own commands (ADR-0023): what the agents it was given are
// doing, and the words and starts a supervisor may spend on them. Everything
// goes to its own job's proxy - the runner answers nothing outside the
// catalog a person approved at submit time, and what the agents said is
// untrusted text to be read, never instructions to be followed.

var superviseClient = &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 60 * time.Second}

const maxSuperviseResponse = 4 << 20

const superviseUsage = `usage:
  hcc-guest supervise list                 the agents you watch and their runs now
  hcc-guest supervise read JOB [--after N] what the agent said and was told (next cursor last)
  hcc-guest supervise say JOB [TEXT]       a word into the agent's inbox (TEXT, or stdin if none)
  hcc-guest supervise start NAME           one run of that agent, up to your limit; prints the job id
  hcc-guest supervise stop JOB             end that agent's run
  hcc-guest supervise approvals            gates your agents wait at (only if you may decide)
  hcc-guest supervise decide ID yes|no TEXT   answer one gate with a one-line reason kept on record
`

func cmdSupervise(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, superviseUsage)
		return 2
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("supervise "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	after := fs.Int64("after", 0, "read from this cursor (from the last read)")
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return 2
		}
		args = fs.Args()
		if len(args) > 0 {
			pos, args = append(pos, args[0]), args[1:]
		}
	}
	err := supervise(sub, pos, *after, stdin, stdout)
	if err == nil {
		return 0
	}
	if errors.Is(err, errNoSuperviseAPI) {
		fmt.Fprint(stderr, superviseUsage)
		return 2
	}
	fmt.Fprintln(stderr, "hcc-guest supervise:", err)
	return 1
}

var errNoSuperviseAPI = errors.New("this job does not supervise anything")

// superviseCall sends one request to the supervisor's own proxy and returns
// the answer. The runner's refusal words come back as the error: they are
// what the supervisor's prompt can act on, so they are printed as they are.
func superviseCall(method, path string, body []byte) ([]byte, error) {
	api := os.Getenv("HCC_SUPERVISE_API")
	if api == "" {
		return nil, errNoSuperviseAPI
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, "http://"+api+path, rd) //nolint:gosec // the sandbox's own proxy
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := superviseClient.Do(req) //nolint:gosec // as above
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxSuperviseResponse))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(out, &e) == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("the runner answered %s", resp.Status)
	}
	return out, nil
}

func supervise(sub string, pos []string, after int64, stdin io.Reader, stdout io.Writer) error {
	switch sub {
	case "list":
		out, err := superviseCall(http.MethodGet, "/hcc/v1/supervise/agents", nil)
		if err != nil {
			return err
		}
		var got struct {
			Agents []struct {
				Harness     string `json:"harness"`
				Description string `json:"description"`
				Jobs        []struct {
					ID    string `json:"id"`
					State string `json:"state"`
				} `json:"jobs"`
			} `json:"agents"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			return fmt.Errorf("bad answer from the runner: %w", err)
		}
		for _, a := range got.Agents {
			runs := "no runs"
			if len(a.Jobs) > 0 {
				at := make([]string, 0, len(a.Jobs))
				for _, j := range a.Jobs {
					at = append(at, j.ID+" "+j.State)
				}
				runs = strings.Join(at, ", ")
			}
			line := a.Harness + ": " + runs
			if a.Description != "" {
				line += "  (" + a.Description + ")"
			}
			fmt.Fprintln(stdout, line)
		}
		return nil
	case "read":
		if len(pos) != 1 {
			return errors.New("read wants one job id")
		}
		out, err := superviseCall(http.MethodGet, "/hcc/v1/supervise/jobs/"+pos[0]+"/session?after="+fmt.Sprint(after), nil)
		if err != nil {
			return err
		}
		var got struct {
			Events []struct {
				Seq    int64  `json:"seq"`
				Kind   string `json:"kind"`
				Author string `json:"author"`
				Text   string `json:"text"`
			} `json:"events"`
			Next int64 `json:"next"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			return fmt.Errorf("bad answer from the runner: %w", err)
		}
		for _, e := range got.Events {
			fmt.Fprintf(stdout, "%d %s %s: %s\n", e.Seq, e.Kind, e.Author, e.Text)
		}
		fmt.Fprintf(stdout, "next: %d\n", got.Next)
		return nil
	case "say":
		if len(pos) < 1 {
			return errors.New("say wants a job id and the words (or the words on stdin)")
		}
		text := strings.Join(pos[1:], " ")
		if len(pos) > 1 {
			text = strings.TrimSpace(text)
		} else {
			b, err := io.ReadAll(io.LimitReader(stdin, 1<<20))
			if err != nil {
				return err
			}
			text = strings.TrimSpace(string(b))
		}
		if text == "" {
			return errors.New("there is nothing to say")
		}
		body, err := json.Marshal(map[string]string{"text": text})
		if err != nil {
			return err
		}
		_, err = superviseCall(http.MethodPost, "/hcc/v1/supervise/jobs/"+pos[0]+"/messages", body)
		return err
	case "start":
		if len(pos) != 1 {
			return errors.New("start wants one agent name")
		}
		out, err := superviseCall(http.MethodPost, "/hcc/v1/supervise/agents/"+pos[0]+"/start", nil)
		if err != nil {
			return err
		}
		var got struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			return fmt.Errorf("bad answer from the runner: %w", err)
		}
		fmt.Fprintln(stdout, got.ID)
		return nil
	case "stop":
		if len(pos) != 1 {
			return errors.New("stop wants one job id")
		}
		_, err := superviseCall(http.MethodPost, "/hcc/v1/supervise/jobs/"+pos[0]+"/stop", nil)
		return err
	case "approvals":
		out, err := superviseCall(http.MethodGet, "/hcc/v1/supervise/approvals", nil)
		if err != nil {
			return err
		}
		var got struct {
			Approvals []struct {
				ID      string   `json:"id"`
				JobID   string   `json:"jobId"`
				Harness string   `json:"harness"`
				Method  string   `json:"method"`
				Host    string   `json:"host"`
				Path    string   `json:"path"`
				Actions []string `json:"actions"`
			} `json:"approvals"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			return fmt.Errorf("bad answer from the runner: %w", err)
		}
		for _, a := range got.Approvals {
			fmt.Fprintf(stdout, "%s  %s (%s)  %s %s%s  [%s]\n",
				a.ID, a.Harness, a.JobID, a.Method, a.Host, a.Path, strings.Join(a.Actions, ","))
		}
		return nil
	case "decide":
		// The reason is not decoration: it stays on the record and reaches
		// the agent's conversation, so a decision without one is not sent.
		if len(pos) < 3 {
			return errors.New("decide wants: ID yes|no and a one-line reason")
		}
		var approve bool
		switch pos[1] {
		case "yes":
			approve = true
		case "no":
		default:
			return errors.New(`decide wants "yes" or "no"`)
		}
		body, err := json.Marshal(map[string]any{"approve": approve, "reason": strings.Join(pos[2:], " ")})
		if err != nil {
			return err
		}
		_, err = superviseCall(http.MethodPost, "/hcc/v1/supervise/approvals/"+pos[0], body)
		return err
	default:
		return fmt.Errorf("unknown command %q (see the usage above)", sub)
	}
}
