package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/operations/internal/client"
	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/store/specfs"
)

// parseArgs parses flags that may appear before or after positional
// arguments ("ops start svc --reason x") and returns the positionals.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, usageError{err.Error()}
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func apiClient() (*client.Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return client.FromEnv(cfg, os.Getenv)
}

type unitView struct {
	ID     string    `json:"id"`
	Unit   core.Unit `json:"unit"`
	Status struct {
		Phase         string         `json:"phase"`
		Health        string         `json:"health"`
		Intent        string         `json:"intent"`
		Sync          string         `json:"sync"`
		PID           int            `json:"pid"`
		Restarts      int            `json:"restarts"`
		Adopted       bool           `json:"adopted"`
		NextRestartAt string         `json:"next_restart_at"`
		Exit          *core.ExitInfo `json:"exit"`
		Message       string         `json:"message"`
	} `json:"status"`
}

func listUnits(ctx context.Context, c *client.Client) ([]unitView, error) {
	var all []unitView
	cursor := ""
	for {
		var page struct {
			Items      []unitView `json:"items"`
			NextCursor string     `json:"next_cursor"`
		}
		path := "/units?limit=500"
		if cursor != "" {
			path += "&cursor=" + url.QueryEscape(cursor)
		}
		if err := c.JSON(ctx, "GET", path, nil, &page, nil); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

// resolve turns a unit name or id into an id.
func resolve(ctx context.Context, c *client.Client, arg string) (core.UnitID, error) {
	if strings.Contains(arg, "/") {
		return core.ParseUnitID(arg)
	}
	units, err := listUnits(ctx, c)
	if err != nil {
		return core.UnitID{}, err
	}
	for _, u := range units {
		if u.Unit.Metadata.Name == arg {
			return core.ParseUnitID(u.ID)
		}
	}
	return core.UnitID{}, &client.Error{Code: "not_found", Message: fmt.Sprintf("unit %q not found", arg), Hint: "run `ops status` to list units"}
}

func unitPath(id core.UnitID) string {
	return "/units/" + id.Node + "/" + id.Provider + "/" + id.Name
}

func statusCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	want, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	c, err := apiClient()
	if err != nil {
		return err
	}
	units, err := listUnits(context.Background(), c)
	if err != nil {
		return err
	}
	if len(want) > 0 {
		var keep []unitView
		for _, u := range units {
			for _, w := range want {
				if u.ID == w || u.Unit.Metadata.Name == w {
					keep = append(keep, u)
				}
			}
		}
		units = keep
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(units)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "UNIT\tPHASE\tHEALTH\tINTENT\tSYNC\tPID\tRESTARTS\tNOTE")
	for _, u := range units {
		s := u.Status
		pid := "-"
		if s.PID > 0 {
			pid = fmt.Sprint(s.PID)
		}
		var note []string
		if s.Adopted {
			note = append(note, "adopted")
		}
		if s.NextRestartAt != "" {
			note = append(note, "next restart "+s.NextRestartAt)
		}
		if s.Exit != nil && s.Phase != "running" {
			switch {
			case s.Exit.Reason == core.ExitCode && s.Exit.Code != nil:
				note = append(note, fmt.Sprintf("exit %d", *s.Exit.Code))
			case s.Exit.Reason == core.ExitSignaled:
				note = append(note, "killed by "+s.Exit.Signal)
			default:
				note = append(note, "exit status unknown")
			}
		}
		if s.Message != "" {
			note = append(note, s.Message)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", u.Unit.Metadata.Name, s.Phase, s.Health, s.Intent, s.Sync, pid, s.Restarts, strings.Join(note, "; "))
	}
	return tw.Flush()
}

type job struct {
	ID       string `json:"id"`
	Action   string `json:"action"`
	State    string `json:"state"`
	Decision *struct {
		Effect string `json:"effect"`
		Reason string `json:"reason"`
	} `json:"decision"`
	Plan *struct {
		Layers [][]struct {
			Unit   string `json:"unit"`
			Action string `json:"action"`
		} `json:"layers"`
		Risk            string   `json:"risk"`
		ConfirmRequired []string `json:"confirm_required"`
	} `json:"plan"`
	Steps []struct {
		Unit  string `json:"unit"`
		State string `json:"state"`
		Error string `json:"error"`
	} `json:"steps"`
	Error *client.Error `json:"error"`
}

func newKey() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "cli-" + hex.EncodeToString(b)
}

// finish prints a job and, unless noWait, waits for it to end.
func finish(ctx context.Context, c *client.Client, j job, noWait bool, stdout io.Writer) error {
	if j.State == "planned" {
		fmt.Fprintf(stdout, "dry run (risk %s, policy: %s)\n", j.Plan.Risk, j.Decision.Effect)
		for i, layer := range j.Plan.Layers {
			var names []string
			for _, s := range layer {
				names = append(names, s.Unit)
			}
			fmt.Fprintf(stdout, "  step %d: %s %s\n", i+1, strings.TrimPrefix(j.Action, "unit."), strings.Join(names, ", "))
		}
		if len(j.Plan.ConfirmRequired) > 0 {
			fmt.Fprintf(stdout, "  needs --confirm %s\n", strings.Join(j.Plan.ConfirmRequired, ","))
		}
		return nil
	}
	fmt.Fprintf(stdout, "job %s %s\n", j.ID, j.State)
	if noWait {
		return nil
	}
	for !terminal(j.State) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		if err := c.JSON(ctx, "GET", "/jobs/"+j.ID, nil, &j, nil); err != nil {
			return err
		}
	}
	fmt.Fprintf(stdout, "job %s %s\n", j.ID, j.State)
	if j.State != "succeeded" {
		for _, s := range j.Steps {
			if s.Error != "" {
				fmt.Fprintf(stdout, "  %s: %s\n", s.Unit, s.Error)
			}
		}
		return fmt.Errorf("job %s %s", j.ID, j.State)
	}
	return nil
}

func terminal(s string) bool {
	switch s {
	case "succeeded", "failed", "rejected", "canceled", "pending_approval":
		return true
	}
	return false
}

func changeFlags(name string, stderr io.Writer) (*flag.FlagSet, *string, *string, *bool, *bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	reason := fs.String("reason", "", "why (recorded in the audit log)")
	confirm := fs.String("confirm", "", "names of protected units, comma separated")
	dry := fs.Bool("dry-run", false, "only show the plan")
	noWait := fs.Bool("no-wait", false, "do not wait for the job to finish")
	return fs, reason, confirm, dry, noWait
}

func actionCmd(action string, args []string, stdout, stderr io.Writer) error {
	fs, reason, confirm, dry, noWait := changeFlags(action, stderr)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return usageError{action + " needs at least one unit or @group"}
	}
	c, err := apiClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	hdr := map[string]string{"Idempotency-Key": newKey()}
	var j job
	if len(pos) == 1 && !strings.HasPrefix(pos[0], "@") {
		id, err := resolve(ctx, c, pos[0])
		if err != nil {
			return err
		}
		body := map[string]any{"reason": *reason, "confirm": *confirm, "dry_run": *dry}
		if err := c.JSON(ctx, "POST", unitPath(id)+"/actions/"+action, body, &j, hdr); err != nil {
			return err
		}
	} else {
		targets := map[string]any{}
		var ids []string
		for _, a := range pos {
			if g, ok := strings.CutPrefix(a, "@"); ok {
				if _, dup := targets["group"]; dup {
					return usageError{"only one @group per command"}
				}
				targets["group"] = g
			} else {
				ids = append(ids, a)
			}
		}
		if len(ids) > 0 {
			targets["ids"] = ids
		}
		body := map[string]any{"action": action, "targets": targets, "reason": *reason, "confirm": *confirm, "dry_run": *dry}
		if err := c.JSON(ctx, "POST", "/actions/batch", body, &j, hdr); err != nil {
			return err
		}
	}
	return finish(ctx, c, j, *noWait, stdout)
}

func deleteCmd(args []string, stdout, stderr io.Writer) error {
	fs, reason, confirm, dry, noWait := changeFlags("delete", stderr)
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"delete needs exactly one unit"}
	}
	c, err := apiClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	id, err := resolve(ctx, c, pos[0])
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("reason", *reason)
	if *confirm != "" {
		q.Set("confirm", *confirm)
	}
	if *dry {
		q.Set("dry_run", "true")
	}
	var j job
	if err := c.JSON(ctx, "DELETE", unitPath(id)+"?"+q.Encode(), nil, &j, map[string]string{"Idempotency-Key": newKey()}); err != nil {
		return err
	}
	return finish(ctx, c, j, *noWait, stdout)
}

func applyCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs, reason, _, dry, noWait := changeFlags("apply", stderr)
	file := fs.String("f", "", "YAML file with one or more units (- for stdin)")
	if _, err := parseArgs(fs, args); err != nil {
		return err
	}
	if *file == "" {
		return usageError{"apply needs -f FILE"}
	}
	var data []byte
	var err error
	if *file == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(*file)
	}
	if err != nil {
		return err
	}
	units, errs := specfs.ParseDocuments(*file, data)
	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintln(stderr, " ", e.String())
		}
		return fmt.Errorf("%s is not a valid unit file", *file)
	}
	c, err := apiClient()
	if err != nil {
		return err
	}
	ctx := context.Background()
	var nodes struct {
		Items []struct {
			Name string `json:"name"`
			Self bool   `json:"self"`
		} `json:"items"`
	}
	if err := c.JSON(ctx, "GET", "/nodes", nil, &nodes, nil); err != nil {
		return err
	}
	node := core.LocalNode
	for _, n := range nodes.Items {
		if n.Self {
			node = n.Name
		}
	}
	for _, u := range units {
		var buf bytes.Buffer
		enc := yaml.NewEncoder(&buf)
		enc.SetIndent(2)
		if err := enc.Encode(&u); err != nil {
			return err
		}
		id := u.ID(node)
		method, path := "PUT", unitPath(id)
		if err := c.JSON(ctx, "GET", path, nil, nil, nil); err != nil {
			ce, ok := err.(*client.Error)
			if !ok || ce.Status != 404 {
				return err
			}
			method, path = "POST", "/units"
		}
		q := url.Values{}
		q.Set("reason", *reason)
		if *dry {
			q.Set("dry_run", "true")
		}
		var j job
		err := c.Do(ctx, client.Request{Method: method, Path: path + "?" + q.Encode(), Body: buf.Bytes(), ContentType: "application/yaml",
			Header: map[string]string{"Idempotency-Key": newKey()}}, &j)
		if err != nil {
			return err
		}
		verb := "updated"
		if method == "POST" {
			verb = "created"
		}
		fmt.Fprintf(stdout, "%s: %s\n", u.Metadata.Name, verb)
		if err := finish(ctx, c, j, *noWait, stdout); err != nil {
			return err
		}
	}
	return nil
}

func logsCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	follow := fs.Bool("f", false, "follow new output")
	n := fs.Int("n", 200, "number of trailing lines")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError{"logs needs exactly one unit"}
	}
	c, err := apiClient()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	id, err := resolve(ctx, c, pos[0])
	if err != nil {
		return err
	}
	path := fmt.Sprintf("%s/logs?tail=%d", unitPath(id), *n)
	if !*follow {
		var out struct {
			Lines []core.LogLine `json:"lines"`
		}
		if err := c.JSON(ctx, "GET", path, nil, &out, nil); err != nil {
			return err
		}
		for _, l := range out.Lines {
			fmt.Fprintln(stdout, l.Text)
		}
		return nil
	}
	return c.Stream(ctx, path+"&follow=1", func(event, data string) error {
		if event != "line" {
			return nil
		}
		var l core.LogLine
		if err := json.Unmarshal([]byte(data), &l); err == nil {
			fmt.Fprintln(stdout, l.Text)
		}
		return nil
	})
}

func tokenCmd(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "create" {
		return usageError{"usage: ops token create --name NAME --scope read|operate|admin [--expires 720h] [--agent]"}
	}
	fs := flag.NewFlagSet("token create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "token name")
	scope := fs.String("scope", "read", "comma-separated scopes: read, operate, admin")
	expires := fs.String("expires", "", "lifetime, for example 720h (default: no expiry)")
	agent := fs.Bool("agent", false, "create an AI agent credential")
	if err := fs.Parse(args[1:]); err != nil {
		return usageError{err.Error()}
	}
	if *name == "" {
		return usageError{"token create needs --name"}
	}
	c, err := apiClient()
	if err != nil {
		return err
	}
	body := map[string]any{"name": *name, "scopes": strings.Split(*scope, ",")}
	if *expires != "" {
		body["expires_in"] = *expires
	}
	if *agent {
		body["kind"] = "agent"
	}
	var out struct {
		ID        string   `json:"id"`
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
		Secret    string   `json:"secret"`
	}
	if err := c.JSON(context.Background(), "POST", "/tokens", body, &out, nil); err != nil {
		return err
	}
	sort.Strings(out.Scopes)
	fmt.Fprintf(stderr, "token %s created (scopes %s); the secret below is shown only once:\n", out.ID, strings.Join(out.Scopes, ","))
	fmt.Fprintln(stdout, out.Secret)
	return nil
}
