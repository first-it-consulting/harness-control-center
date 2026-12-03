package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// sessionRelay sits between Claude Code and the runner for a live session
// (ADR-0022). The agent talks its stream JSON on stdin and stdout; the
// runner is reached through the sandbox's proxy, the VM's only way out:
//
//	POST /hcc/v1/session/events   what the agent printed
//	GET  /hcc/v1/session/inbox    what people answered
//
// The relay copies the agent's lines to its own stdout, so the console
// keeps the same record it always had, and it never kills the agent over a
// proxy problem: a batch that cannot be posted is retried while the proxy
// is unreachable, a batch the runner refuses is named and dropped at once,
// and either way the run goes on without it.
const (
	sessionMaxLine = 4 << 20 // one stream line from the agent
	flushLines     = 64      // post at most this many lines at once
	// maxBatchBytes stays under what the runner takes for one POST (1 MiB):
	// a batch counted only in lines can hold many times that, and a batch
	// the runner refuses is refused every time it is sent.
	maxBatchBytes = 512 << 10
	flushEvery    = 200 * time.Millisecond
	retryMax      = 30 * time.Second // how long one batch keeps trying
)

// userLineText is what Claude Code expects on stdin for one message. The
// keys are written out in this order on purpose: it is the shape its stream
// input documents, and the runner reads it back.
func userLineText(text string) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":`)
	b, err := json.Marshal(text)
	if err != nil {
		return nil, err
	}
	buf.Write(b)
	buf.WriteString(`}]}}`)
	return buf.Bytes(), nil
}

// sessionRelay runs the command and returns its exit code.
func sessionRelay(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	// init exports the proxy's address for this command, as it does for the
	// plugin shim and the subagent command; HCC_PROXY itself is init's own
	// variable and is not in the agent's environment.
	api := os.Getenv("HCC_SESSION_API")
	if len(args) == 0 || api == "" {
		fmt.Fprintln(stderr, "hcc-guest session: HCC_SESSION_API and a command are required")
		return 2
	}
	base := "http://" + api + "/hcc/v1/session"
	// Straight to the sandbox's own proxy: never through a proxy.
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 90 * time.Second}

	// The whole of stdin is the first prompt: init hands it the task file,
	// which is often more than one line.
	promptBytes, err := io.ReadAll(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "hcc-guest session: reading the prompt:", err)
		return 1
	}
	prompt := strings.TrimSuffix(string(promptBytes), "\n")

	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // the agent's own command, from init
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		fmt.Fprintln(stderr, "hcc-guest session:", err)
		return 1
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintln(stderr, "hcc-guest session:", err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(stderr, "hcc-guest session:", err)
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	agent := &lineWriter{w: in}
	line, err := userLineText(prompt)
	if err != nil {
		fmt.Fprintln(stderr, "hcc-guest session:", err)
		return 1
	}
	if err := agent.write(line); err != nil {
		fmt.Fprintln(stderr, "hcc-guest session: the agent closed its input:", err)
	}

	// The agent's lines: copied out for the console and queued for the runner.
	lines := make(chan string, flushLines)
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 0, 64<<10), sessionMaxLine)
		for sc.Scan() {
			b := sc.Bytes()
			// The console keeps the record it always had. A copy that
			// cannot be written is not worth stopping a conversation
			// for, so the error is seen here and not acted on.
			_, _ = stdout.Write(append(bytes.Clone(b), '\n'))
			lines <- string(bytes.Clone(b))
		}
		if err := sc.Err(); err != nil {
			fmt.Fprintln(stderr, "hcc-guest session:", err)
		}
		close(lines)
	}()

	posted := make(chan struct{})
	go func() {
		defer close(posted)
		postStream(ctx, client, base, lines, stderr)
	}()

	inboxLoop(ctx, client, base, agent, stderr)

	// Wait only after the reader is done: Wait closes the pipe, and output
	// that is still in flight would be lost.
	<-scanDone
	agent.close()
	err = cmd.Wait()
	// The last batch goes out before anything is cancelled: the runner must
	// see how the agent ended.
	<-posted
	cancel()

	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		return ee.ExitCode()
	case err != nil:
		fmt.Fprintln(stderr, "hcc-guest session:", err)
		return 1
	}
	return 0
}

// lineWriter guards the agent's stdin: the relay writes the prompt and the
// inbox writes messages, and closing it is how the agent is told to finish.
type lineWriter struct {
	mu sync.Mutex
	w  io.WriteCloser
}

func (l *lineWriter) write(line []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w == nil {
		return nil
	}
	_, err := l.w.Write(append(line, '\n'))
	return err
}

func (l *lineWriter) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w != nil {
		_ = l.w.Close()
		l.w = nil
	}
}

// postStream carries the agent's lines to the runner in batches: at most
// flushLines at a time, or what gathered in flushEvery. It ends when the
// agent's output ends, so the last lines are never dropped.
func postStream(ctx context.Context, client *http.Client, base string, lines <-chan string, stderr io.Writer) {
	var batch []byte
	n := 0
	timer := time.NewTimer(flushEvery)
	defer timer.Stop()
	flush := func() {
		if n == 0 {
			return
		}
		// A batch of output is worth waiting for even while the session is
		// closing: the runner needs to see how the agent ended.
		pctx, cancel := context.WithTimeout(context.Background(), retryMax)
		postWithRetry(pctx, client, base+"/events", batch, stderr)
		cancel()
		batch, n = nil, 0
	}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				flush()
				return
			}
			if n > 0 && len(batch)+len(line)+1 > maxBatchBytes {
				flush()
			}
			batch = append(append(batch, line...), '\n')
			n++
			if n >= flushLines {
				flush()
			}
		case <-timer.C:
			flush()
			timer.Reset(flushEvery)
		case <-ctx.Done():
			flush()
			return
		}
	}
}

// postWithRetry keeps trying a batch while the proxy comes and goes; after
// retryMax it gives up on that batch and says so, but the agent keeps
// running: losing output is bad, stopping the work is worse.
func postWithRetry(ctx context.Context, client *http.Client, url string, body []byte, stderr io.Writer) {
	wait := 250 * time.Millisecond
	deadline := time.Now().Add(retryMax)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body)) //nolint:gosec // the sandbox's own proxy
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/x-ndjson")
		resp, err := client.Do(req) //nolint:gosec // as above
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
			_ = resp.Body.Close()
			if resp.StatusCode < 400 {
				return
			}
			err = fmt.Errorf("proxy answered %s", resp.Status)
		}
		// A refusal (4xx) will not fix itself: say so and move on. Holding
		// the pipeline open for the whole retry window would stop the
		// agent's output and can lose the line that ends a turn.
		if strings.Contains(err.Error(), "proxy answered 4") {
			fmt.Fprintf(stderr, "hcc-guest session: the runner refused %d bytes of output: %v\n", len(body), err)
			return
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			fmt.Fprintf(stderr, "hcc-guest session: dropped %d bytes of output: %v\n", len(body), err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if wait *= 2; wait > 5*time.Second {
			wait = 5 * time.Second
		}
	}
}

// inboxLoop brings the agent what people wrote, and closes its input when
// the session should end.
func inboxLoop(ctx context.Context, client *http.Client, base string, agent *lineWriter, stderr io.Writer) {
	wait := 250 * time.Millisecond
	pause := func() {
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		if wait *= 2; wait > 5*time.Second {
			wait = 5 * time.Second
		}
	}
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/inbox?wait=25", nil) //nolint:gosec // the sandbox's own proxy
		if err != nil {
			return
		}
		resp, err := client.Do(req) //nolint:gosec // as above
		if err != nil {
			if ctx.Err() == nil {
				pause()
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNoContent {
			wait = 250 * time.Millisecond
			continue // nothing to say right now
		}
		if resp.StatusCode != http.StatusOK {
			// A proxy that answers badly must not be hammered: wait like a
			// failed request.
			fmt.Fprintf(stderr, "hcc-guest session: the inbox answered %s\n", resp.Status)
			pause()
			continue
		}
		wait = 250 * time.Millisecond
		var got struct {
			Messages []string `json:"messages"`
			End      bool     `json:"end"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			// A runner that answers garbage must not be hammered either:
			// this is a failed request like any other.
			fmt.Fprintln(stderr, "hcc-guest session: bad answer from the runner:", err)
			pause()
			continue
		}
		for _, m := range got.Messages {
			line, err := userLineText(m)
			if err != nil {
				continue
			}
			if err := agent.write(line); err != nil {
				return // the agent is gone
			}
		}
		if got.End {
			agent.close()
			return
		}
	}
}
