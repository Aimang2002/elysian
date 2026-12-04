// Command hearth is the single entry point of Hearth: the manager daemon
// (serve), local administration (admin, import-legacy) and the API client
// commands.
package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"

	"github.com/Aimang2002/hearth/internal/client"
	"github.com/Aimang2002/hearth/internal/config"
	"github.com/Aimang2002/hearth/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// getenv reads the environment with the SPEC-0011 fallback: HEARTH_* first,
// then the old OPS_* name, which logs one deprecation line per name.
var getenv = sync.OnceValue(func() config.Getenv {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	return config.CompatEnv(os.Getenv, func(old, new string) {
		log.Warn("deprecated environment variable: rename it (the old name works until the next major version)",
			"old", old, "new", new)
	})
})

func usage(w io.Writer) {
	fmt.Fprint(w, `usage: hearth <command> [flags]

daemon and local administration (no running manager needed):
  serve                       run the manager in the foreground
  admin init [--username U] [--cli-token]
                              create the first admin account (and, if asked, a 90-day fallback CLI token)
  admin passwd [--username U] change an account password
  import-legacy --from DIR    convert old services.d/*.json into units.d/*.yaml
  sentinel [--config F]       external watchdog for another machine (VPS): notify when the panel is unreachable
  mcp --agent NAME            MCP server (stdio) for an AI on this server, delegated to the agent
  mcp --url U --credential-file F
                              MCP server (stdio) for an AI elsewhere, with the agent's credential
  version                     print the version

API clients (use $HEARTH_TOKEN or $HEARTH_HOME/cli-token, and $HEARTH_SERVER or the running manager):
  status [UNIT...]                    show units
  start|stop|restart TARGET...        TARGET is a unit name, a unit id or @group
  logs [-f] [-n N] UNIT               show (and follow) a unit's output
  apply -f FILE                       create or update units from YAML (- for stdin)
  delete UNIT                         stop a unit and remove its spec
  token create --name N --scope S     create an API token (the secret is shown once)

Run "hearth <command> -h" for the flags of a command.
`)
}

// run executes a command and returns the exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	var err error
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "hearth", version.Version)
		return 0
	case "help", "--help", "-h":
		usage(stdout)
		return 0
	case "serve":
		return serve(args[1:], stderr)
	case "admin":
		err = adminCmd(args[1:], stdin, stdout, stderr)
	case "sentinel":
		err = sentinelCmd(args[1:], stdout, stderr)
	case "import-legacy":
		err = importLegacy(args[1:], stdout, stderr)
	case "status":
		err = statusCmd(args[1:], stdout, stderr)
	case "start", "stop", "restart":
		err = actionCmd(args[0], args[1:], stdout, stderr)
	case "logs":
		err = logsCmd(args[1:], stdout, stderr)
	case "apply":
		err = applyCmd(args[1:], stdin, stdout, stderr)
	case "delete":
		err = deleteCmd(args[1:], stdout, stderr)
	case "token":
		err = tokenCmd(args[1:], stdout, stderr)
	case "mcp":
		err = mcpCmd(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "hearth: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
	if err == nil {
		return 0
	}
	var ue usageError
	if errors.As(err, &ue) {
		fmt.Fprintln(stderr, "hearth:", ue.msg)
		return 2
	}
	var ae *client.Error
	if errors.As(err, &ae) {
		fmt.Fprintf(stderr, "hearth: %s: %s\n", ae.Code, ae.Message)
		if ae.Hint != "" {
			fmt.Fprintln(stderr, "hint:", ae.Hint)
		}
		if fields, ok := ae.Details["fields"].([]any); ok {
			for _, f := range fields {
				if m, ok := f.(map[string]any); ok {
					fmt.Fprintf(stderr, "  %v:%v %v: %v\n", m["file"], m["line"], m["field"], m["message"])
				}
			}
		}
		return 1
	}
	fmt.Fprintln(stderr, "hearth:", err)
	return 1
}

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }
