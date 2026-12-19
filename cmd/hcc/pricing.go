package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/budget"
	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// cmdRunnerPricing sends a price table to the runner (ADR-0030). The
// file is written first - this runs as the config's owner (the CLI over
// ssh runs as root), because a hardened runner's daemon cannot write its
// own root-owned config at all. Then the daemon is asked to wear the
// table from its next jobs, without a restart - a job already running
// keeps the price it started with. The table arrives as JSON on stdin,
// the way the settings arrive.
//
// With no daemon answering the socket, the file alone is written: a
// runner that is down wears the table when it comes up. A refusal from a
// daemon that does answer cannot happen after the file is written - the
// daemon checks the same bounds ApplyPricing checked - but if one ever
// does, it is reported, and the file holds the table for the next start.
func cmdRunnerPricing(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "set" {
		fmt.Fprintf(stderr, "hcc runner pricing: expected set (the price table as JSON on stdin)\n\n%s", usage)
		return exitUsage
	}
	fs := flag.NewFlagSet("runner pricing set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	config := fs.String("config", "/etc/hcc/runner.yaml", "runner configuration file")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	var table map[string]budget.Price
	dec := json.NewDecoder(io.LimitReader(stdin, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&table); err != nil {
		fmt.Fprintln(stderr, "hcc runner pricing set: invalid price table on stdin:", err)
		return exitInvalid
	}
	cfg, err := runnerd.LoadConfig(*config)
	if err != nil {
		fmt.Fprintln(stderr, "hcc runner pricing:", err)
		return exitInvalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The file is written first: the daemon cannot write a root-owned
	// config (a hardened runner keeps /etc read-only for it), and a table
	// that passes ApplyPricing's bounds passes the daemon's too.
	if werr := runnerd.ApplyPricing(*config, table); werr != nil {
		fmt.Fprintln(stderr, "hcc runner pricing set:", werr)
		return exitInvalid
	}
	err = runnerd.NewUnixClient(cfg.Socket).Pricing(ctx, table)
	var apiErr *runnerd.APIError
	if errors.As(err, &apiErr) {
		// The daemon answered: its word is the word. The file holds the
		// table for the next start either way.
		fmt.Fprintln(stderr, "hcc runner pricing set:", apiErr.Message)
		return exitInvalid
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		// No daemon on the socket: the file alone holds the table.
		fmt.Fprintln(stdout, "The runner is not answering; the prices are saved for its next start.")
		return exitOK
	}
	fmt.Fprintln(stdout, "Saved the prices. They apply to the runner's next jobs.")
	return exitOK
}
