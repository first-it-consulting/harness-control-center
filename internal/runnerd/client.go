package runnerd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
	"github.com/first-it-consulting/harness-control-center/internal/spec"
)

// Client talks to a runner daemon.
type Client struct {
	http *http.Client
}

// baseURL is a placeholder host: every connection goes to the dialer.
const baseURL = "http://runner"

// NewUnixClient connects to a daemon's local socket.
func NewUnixClient(socket string) *Client {
	return newClient(func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	})
}

var (
	// sshHostRe forbids a leading '-' so a host can never be parsed as an
	// ssh option (e.g. "-oProxyCommand=...").
	sshHostRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._@-]{0,252}$`)
	// The remote socket path is passed through the remote shell, so only
	// shell-inert characters are allowed.
	remotePathRe = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,255}$`)
)

// sshOptions go on every ssh and scp to a runner host: never ask for a
// password (BatchMode), and give up connecting after ConnectTimeout. With
// ConnectTimeout ssh connects without blocking, which also avoids macOS
// failing a plain blocking connect to some LAN names ("Undefined error: 0").
var sshOptions = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}

// SSHArgs returns ssh's (or scp's) options for a runner host, then rest.
func SSHArgs(rest ...string) []string {
	return append(append([]string(nil), sshOptions...), rest...)
}

// NewSSHClient reaches a remote daemon through ssh, using the user's ssh
// configuration (host keys, keys, jump hosts): each connection runs
// "hcc runner stdio" on the remote host, which relays to its local
// socket. Nothing listens on the network.
func NewSSHClient(host, remoteSocket string) (*Client, error) {
	if !sshHostRe.MatchString(host) {
		return nil, fmt.Errorf("runnerd: invalid ssh host %q", host)
	}
	if !remotePathRe.MatchString(remoteSocket) {
		return nil, fmt.Errorf("runnerd: invalid remote socket path %q", remoteSocket)
	}
	return newClient(func(ctx context.Context) (net.Conn, error) {
		//nolint:gosec // host and socket are validated above; "--" ends ssh's options
		cmd := exec.CommandContext(ctx, "ssh", SSHArgs("-T", "--", host,
			"hcc", "runner", "stdio", "--socket", remoteSocket)...)
		return commandConn(cmd)
	}), nil
}

func newClient(dial func(context.Context) (net.Conn, error)) *Client {
	return &Client{http: &http.Client{Transport: &http.Transport{
		DialContext:     func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		MaxIdleConns:    2,
		IdleConnTimeout: 30 * time.Second,
	}}}
}

// CodeKilled marks the error body of a refusal the kill switch gives:
// the message is for a person, the code is for the Control Center's
// mapping to "accept jobs again on the Runners page".
const CodeKilled = "killed"

// APIError is an error reported by the daemon. Code is the machine-
// readable marker the daemon sent with it ("" when it sent none).
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string { return e.Message }

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("runner unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct{ Error, Code string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &APIError{Status: resp.StatusCode, Code: e.Code, Message: e.Error}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

// Submit sends a harness document and returns the job ID.
func (c *Client) Submit(ctx context.Context, harnessYAML []byte) (string, error) {
	var out struct{ ID string }
	if err := c.do(ctx, http.MethodPost, "/v1/jobs", bytes.NewReader(harnessYAML), &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// Probe tests one MCP server definition on this runner: the runner starts
// the server in its own sandbox, asks for its tools and stops it again.
// The answer is the server's tools and its idea of its own name and
// version.
func (c *Client) Probe(ctx context.Context, srv spec.MCPServer) (runner.ProbeAnswer, error) {
	body, err := json.Marshal(struct {
		Server spec.MCPServer `json:"server"`
	}{srv})
	if err != nil {
		return runner.ProbeAnswer{}, err
	}
	var out runner.ProbeAnswer
	return out, c.do(ctx, http.MethodPost, "/v1/mcp/probe", bytes.NewReader(body), &out)
}

// AddSchedule sends a harness that has a trigger.
func (c *Client) AddSchedule(ctx context.Context, harnessYAML []byte) (runner.Schedule, error) {
	var sc runner.Schedule
	return sc, c.do(ctx, http.MethodPost, "/v1/schedules", bytes.NewReader(harnessYAML), &sc)
}

// Schedules lists the runner's schedules.
func (c *Client) Schedules(ctx context.Context) ([]runner.Schedule, error) {
	var out []runner.Schedule
	return out, c.do(ctx, http.MethodGet, "/v1/schedules", nil, &out)
}

// GetSchedule returns one schedule.
func (c *Client) GetSchedule(ctx context.Context, id string) (runner.Schedule, error) {
	var sc runner.Schedule
	if err := sandbox.ValidateID(id); err != nil {
		return sc, err
	}
	return sc, c.do(ctx, http.MethodGet, "/v1/schedules/"+id, nil, &sc)
}

// ScheduleAction pauses, resumes or deletes a schedule.
func (c *Client) ScheduleAction(ctx context.Context, id, action string) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	switch action {
	case "pause", "resume":
		return c.do(ctx, http.MethodPost, "/v1/schedules/"+id+"/"+action, nil, nil)
	case "delete":
		return c.do(ctx, http.MethodDelete, "/v1/schedules/"+id, nil, nil)
	default:
		return fmt.Errorf("runnerd: unknown schedule action %q", action)
	}
}

// Approvals lists the requests waiting for a decision.
func (c *Client) Approvals(ctx context.Context) ([]runner.Approval, error) {
	var out []runner.Approval
	return out, c.do(ctx, http.MethodGet, "/v1/approvals", nil, &out)
}

// Decide approves or denies a pending request.
func (c *Client) Decide(ctx context.Context, id string, approve bool) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]bool{"approve": approve})
	return c.do(ctx, http.MethodPost, "/v1/approvals/"+id, bytes.NewReader(body), nil)
}

// Info returns the runner's status.
func (c *Client) Info(ctx context.Context) (runner.Status, error) {
	var st runner.Status
	return st, c.do(ctx, http.MethodGet, "/v1/info", nil, &st)
}

// List returns all jobs.
func (c *Client) List(ctx context.Context) ([]runner.Job, error) {
	var jobs []runner.Job
	return jobs, c.do(ctx, http.MethodGet, "/v1/jobs", nil, &jobs)
}

// Get returns one job.
func (c *Client) Get(ctx context.Context, id string) (runner.Job, error) {
	var j runner.Job
	if err := sandbox.ValidateID(id); err != nil {
		return j, err
	}
	return j, c.do(ctx, http.MethodGet, "/v1/jobs/"+id, nil, &j)
}

// Cancel stops one job.
func (c *Client) Cancel(ctx context.Context, id string) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/v1/jobs/"+id+"/cancel", nil, nil)
}

// Decisions returns the approval decisions the runner has recorded: only
// the given job's, or - with an empty job - every one it still remembers,
// which is what the Approvals page shows.
func (c *Client) Decisions(ctx context.Context, jobID string) ([]runner.ApprovalDecision, error) {
	path := "/v1/approvals/decisions"
	if jobID != "" {
		if err := sandbox.ValidateID(jobID); err != nil {
			return nil, err
		}
		path += "?job=" + jobID
	}
	var out []runner.ApprovalDecision
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeApprove takes approving away from a supervisor job, for as long as
// that job lives. The gate itself stays: a person can still answer it.
func (c *Client) RevokeApprove(ctx context.Context, id string) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/v1/jobs/"+id+"/revoke-approve", nil, nil)
}

// Session returns a live session's conversation: the events after the
// given sequence number, or all of them for 0 (ADR-0022). It works after
// the job ended, which is when people usually come back to read it.
func (c *Client) Session(ctx context.Context, id string, after int64) ([]runner.SessionEvent, error) {
	if err := sandbox.ValidateID(id); err != nil {
		return nil, err
	}
	path := "/v1/jobs/" + id + "/session"
	if after > 0 {
		path += "?after=" + strconv.FormatInt(after, 10)
	}
	var out struct {
		Events []runner.SessionEvent `json:"events"`
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Events, nil
}

// SendMessage writes a message to a live session as the person using this
// runner. A job that is not a session answers 404, one that has ended 409.
func (c *Client) SendMessage(ctx context.Context, id, text string) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/v1/jobs/"+id+"/messages", bytes.NewReader(body), nil)
}

// EndSession ends a live session: the agent is closed and the job finishes
// with its results.
func (c *Client) EndSession(ctx context.Context, id string) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/v1/jobs/"+id+"/end", nil, nil)
}

// HarnessUpdate starts an update of one image on the runner, or a rollback
// to the image it carried before (action "update" or "rollback"). The
// runner builds it in the background and its status reports the state; the
// version and the integrity are the registry's, and the runner checks them
// again before anything runs. There is no URL: the runner builds the fetch
// URL from the version itself.
func (c *Client) HarnessUpdate(ctx context.Context, image, version, integrity, action, by string) error {
	body, err := json.Marshal(struct {
		Image     string `json:"image"`
		Version   string `json:"version"`
		Integrity string `json:"integrity"`
		Action    string `json:"action"`
		By        string `json:"by"`
	}{image, version, integrity, action, by})
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, "/v1/harness-update", bytes.NewReader(body), nil)
}

// KeptImages lists the images the runner keeps on disk for image: the live
// one and the previous one, each with the version its manifest names, the
// moment its directory was written and the bytes it holds.
func (c *Client) KeptImages(ctx context.Context, image string) ([]runner.KeptImage, error) {
	var out []runner.KeptImage
	err := c.do(ctx, http.MethodGet, "/v1/images/"+url.PathEscape(image)+"/kept", nil, &out)
	return out, err
}

// DeleteKeptImage removes the kept image a version names and returns the
// bytes the delete freed. by names whoever asked; it reaches the runner's
// update log as a name and nothing else.
func (c *Client) DeleteKeptImage(ctx context.Context, image, version, by string) (int64, error) {
	var out struct {
		Freed int64 `json:"freed"`
	}
	err := c.do(ctx, http.MethodDelete,
		"/v1/images/"+url.PathEscape(image)+"/kept/"+url.PathEscape(version)+"?by="+url.QueryEscape(by), nil, &out)
	return out.Freed, err
}

// RemoveImage removes a base that was added and returns the bytes it freed.
func (c *Client) RemoveImage(ctx context.Context, image, by string) (int64, error) {
	var out struct {
		Freed int64 `json:"freed"`
	}
	err := c.do(ctx, http.MethodDelete, "/v1/images/"+url.PathEscape(image)+"?by="+url.QueryEscape(by), nil, &out)
	return out.Freed, err
}

// ImageHold holds new jobs for an image on the runner: they queue while the
// lease runs, as they do across the few ms of a swap. An update driven over
// ssh holds the image before it waits for the jobs that already boot from
// it, renews the lease on every poll, and ReleaseImage takes the hold off
// again. ttl is how long the lease lasts; nothing (0 or less) leaves it to
// the runner's default.
func (c *Client) ImageHold(ctx context.Context, image string, ttl time.Duration) error {
	path, err := imageHoldPath(image)
	if err != nil {
		return err
	}
	if ttl > 0 {
		path += "?ttl=" + strconv.FormatInt(int64(ttl/time.Second), 10)
	}
	return c.do(ctx, http.MethodPost, path, nil, nil)
}

// ReleaseImage lets the jobs an image's hold queued start again.
func (c *Client) ReleaseImage(ctx context.Context, image string) error {
	path, err := imageHoldPath(image)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// ImageHoldState reports whether an image is held and how many jobs still
// boot from it: what an update polls while it waits for them.
func (c *Client) ImageHoldState(ctx context.Context, image string) (runner.ImageHold, error) {
	path, err := imageHoldPath(image)
	if err != nil {
		return runner.ImageHold{}, err
	}
	var out runner.ImageHold
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// imageHoldPath is the hold's path for an image, checked as strictly as the
// daemon checks it: the name goes into a URL path.
func imageHoldPath(image string) (string, error) {
	if !runner.ImageRe.MatchString(image) {
		return "", fmt.Errorf("runnerd: invalid image name %q", image)
	}
	return "/v1/images/" + image + "/hold", nil
}

// KillAll engages the kill switch.
func (c *Client) KillAll(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/kill", nil, nil)
}

// Resume releases the kill switch.
func (c *Client) Resume(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/resume", nil, nil)
}

// Console writes a job's console log to w.
func (c *Client) Console(ctx context.Context, id string, w io.Writer) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/jobs/"+id+"/console", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("runner unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &APIError{Status: resp.StatusCode, Message: resp.Status}
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// Results writes a job's results archive to w.
func (c *Client) Results(ctx context.Context, id string, w io.Writer) error {
	if err := sandbox.ValidateID(id); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/jobs/"+id+"/results", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("runner unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &APIError{Status: resp.StatusCode, Message: e.Error}
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// Follow calls fn for each event of job id, from the first, until the
// job is terminal (it then returns that final event), fn returns false,
// or ctx ends.
func (c *Client) Follow(ctx context.Context, id string, fn func(runner.Event) bool) (runner.Event, error) {
	var last runner.Event
	if err := sandbox.ValidateID(id); err != nil {
		return last, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/events?job="+id, nil)
	if err != nil {
		return last, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return last, fmt.Errorf("runner unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return last, &APIError{Status: resp.StatusCode, Message: resp.Status}
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		var e runner.Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return last, fmt.Errorf("runnerd: bad event: %w", err)
		}
		if e.To == "" {
			return last, errors.New("runnerd: " + string(sc.Bytes()))
		}
		last = e
		if !fn(e) || e.To.Terminal() {
			return last, nil
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return last, err
	}
	return last, ctx.Err()
}
