// Command cli is a loopback-only client of the V3 service. It never opens platform storage.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type command struct {
	name, path string
	// Path placeholders are positional. Flags are specific to the operation.
	flags string
	input string
}

var commands = []command{
	{"capabilities", "capabilities", "category q tag offset limit", ""},
	{"capability", "capabilities/{id}/versions/{version}", "", ""},
	{"scenarios", "scenarios", "project_id q before_id before_version limit", ""},
	{"scenario", "scenarios/{id}/versions/{version}", "", ""},
	{"compare", "scenarios/compare", "left_id! left_version! right_id! right_version!", ""},
	{"create", "scenarios", "", "scenario.json"},
	{"copy", "scenarios", "project_id", "saved-scenario.json"},
	{"revise", "scenarios/{id}/versions", "", "revision.json"},
	{"preview", "plans", "", "preview.json"},
	{"plan", "plans/{id}", "", ""},
	{"submit", "runs", "key! retry_of", "plan.json"},
	{"run", "runs/{id}", "", ""},
	{"events", "runs/{id}/events", "event_stream_version! after_seq limit", ""},
	{"cancel", "runs/{id}/cancel", "event_stream_version! key! reason!", ""},
	{"reconcile", "runs/{id}/reconcile", "key!", "receipt.json"},
	{"reconciliation", "runs/{id}/reconciliations/{rid}", "", ""},
	{"evaluations", "runs/{id}/evaluations", "", ""},
	{"reevaluate", "runs/{id}/reevaluate", "key!", "rule.json"},
	{"report", "runs/{id}/report", "version", ""},
	{"samples", "samples", "project_id! offset", ""},
	{"upload", "samples", "project_id! file_id key!", "sample.flow"},
	{"evidence-list", "runs/{id}/evidence", "limit after_id", ""},
	{"evidence", "runs/{id}/evidence/{evidence}", "report_id report_version", ""},
	{"download", "runs/{id}/evidence/{evidence}/content", "report_id report_version output!", ""},
	{"review-save", "retrospectives", "", "review.json"},
	{"review", "retrospectives/{id}", "version!", ""},
	{"review-export", "retrospectives/{id}/export", "version!", ""},
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	status := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	cancel()
	os.Exit(status)
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: cli [--port 8095] COMMAND [flags] [arguments]")
	fmt.Fprintln(w, "Use - for stdin. Recover a submission with the original --key suffix, plan and --retry-of (if supplied).")
	fmt.Fprintln(w, "Use the snapshot event_stream_version for events and cancel. Repeat --tag to intersect tags.")
	fmt.Fprintln(w, "Use --retry-of RUN_ID with a new key only for a new attempt of an eligible failed Run.")
	for _, cmd := range commands {
		args := []string{cmd.name}
		for _, field := range strings.Fields(cmd.flags) {
			key := strings.TrimSuffix(field, "!")
			option := "--" + strings.ReplaceAll(key, "_", "-") + " " + key
			if key == field {
				option = "[" + option + "]"
			}
			args = append(args, option)
		}
		for _, part := range strings.Split(cmd.path, "/") {
			if strings.HasPrefix(part, "{") {
				args = append(args, part)
			}
		}
		if cmd.input != "" {
			args = append(args, cmd.input)
		}
		fmt.Fprintln(w, " ", strings.Join(args, " "))
	}
}

type call struct {
	command
	endpoint                                              string
	scenarioWrite                                         scenarioWrite
	key, reason, file, output, project                    string
	id, version, reviewID, retryOf, operation, evidenceID string
}

var segment = regexp.MustCompile("^[a-zA-Z0-9_-][a-zA-Z0-9_.:-]*$")
var hexDigest = regexp.MustCompile("^[a-f0-9]{64}$")

func parse(args []string) (call, error) {
	fs := flag.NewFlagSet("cli", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 8095, "local service port")
	if err := fs.Parse(args); err != nil {
		return call{}, err
	}
	if *port < 1 || *port > 65535 {
		return call{}, errors.New("invalid loopback port")
	}
	if fs.NArg() == 0 || fs.Arg(0) == "help" {
		return call{}, flag.ErrHelp
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == fs.Arg(0) })
	if i < 0 {
		return call{}, errors.New("unknown command, use cli help")
	}
	c := call{command: commands[i]}
	opts := flag.NewFlagSet(c.name, flag.ContinueOnError)
	opts.SetOutput(io.Discard)
	query := url.Values{}
	for _, field := range strings.Fields(c.flags) {
		key := strings.TrimSuffix(field, "!")
		opts.Func(strings.ReplaceAll(key, "_", "-"), key, func(v string) error {
			if strings.TrimSpace(v) == "" || key != "tag" && query.Has(key) {
				return errors.New("empty or repeated flag")
			}
			query.Add(key, v)
			return nil
		})
	}
	if err := opts.Parse(fs.Args()[1:]); err != nil {
		return call{}, err
	}
	for _, field := range strings.Fields(c.flags) {
		if key, required := strings.CutSuffix(field, "!"); required && !query.Has(key) {
			return call{}, fmt.Errorf("missing --%s", strings.ReplaceAll(key, "_", "-"))
		}
	}
	if query.Has("event_stream_version") && !hexDigest.MatchString(query.Get("event_stream_version")) {
		return call{}, errors.New("invalid stream version")
	}
	if query.Has("report_id") != query.Has("report_version") || query.Has("before_id") != query.Has("before_version") {
		return call{}, errors.New("provide both ID and version")
	}
	c.key, c.reason, c.output = query.Get("key"), query.Get("reason"), query.Get("output")
	c.retryOf = query.Get("retry_of")
	if c.retryOf != "" && !segment.MatchString(c.retryOf) {
		return call{}, errors.New("invalid --retry-of Run ID")
	}
	for _, name := range []string{"key", "reason", "output", "retry_of"} {
		query.Del(name)
	}
	if c.name == "copy" {
		c.project = query.Get("project_id")
		query.Del("project_id")
	}
	if c.name == "events" && !query.Has("after_seq") {
		query.Set("after_seq", "0")
	}
	if c.name == "samples" && !query.Has("offset") {
		query.Set("offset", "0")
	}
	parts := strings.Split(c.path, "/")
	rest := opts.Args()
	for i, p := range parts {
		if !strings.HasPrefix(p, "{") {
			continue
		}
		if len(rest) == 0 || !segment.MatchString(rest[0]) {
			return call{}, fmt.Errorf("missing or invalid %s", p)
		}
		switch p {
		case "{id}":
			c.id = rest[0]
		case "{evidence}":
			c.evidenceID = rest[0]
		case "{rid}":
			c.reviewID = rest[0]
		case "{version}":
			c.version = rest[0]
		}
		parts[i], rest = rest[0], rest[1:]
	}
	if c.input != "" {
		if len(rest) == 0 || rest[0] == "" {
			return call{}, fmt.Errorf("missing %s", c.input)
		}
		c.file, rest = rest[0], rest[1:]
	}
	if len(rest) != 0 {
		return call{}, errors.New("unexpected argument, put flags before positional arguments")
	}
	c.endpoint = "http://127.0.0.1:" + strconv.Itoa(*port) + "/api/v3/" + strings.Join(parts, "/")
	if len(query) > 0 {
		c.endpoint += "?" + query.Encode()
	}
	return c, nil
}

func run(ctx context.Context, args []string, in io.Reader, out, diag io.Writer) int {
	c, err := parse(args)
	if errors.Is(err, flag.ErrHelp) {
		usage(out)
		return 0
	}
	if err != nil {
		fmt.Fprintln(diag, err)
		return 2
	}
	timeout := 30 * time.Second
	if c.name == "upload" || c.name == "download" {
		timeout = 3 * time.Minute
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if err := c.execute(ctx, client, in, out); err != nil {
		fmt.Fprintln(diag, err)
		return 1
	}
	return 0
}
