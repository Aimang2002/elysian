package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/mcp"
	"github.com/Aimang2002/elysian/internal/version"
)

// mcpCmd is `elysian mcp`: the stdio MCP server for an AI on this machine
// (SPEC-0007 3.5, ADR-0016).
//
//	elysian mcp --agent NAME                               on the server: delegate to the agent over the local socket
//	elysian mcp --url https://… --credential-file FILE     anywhere: the agent's ops_agt_ credential over HTTPS
func mcpCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "local: the agent to delegate to (over $ELYSIAN_HOME/run/elysian.sock)")
	rawURL := fs.String("url", "", "remote: the panel address, https://…")
	credFile := fs.String("credential-file", "", "remote: file with the agent's ops_agt_ credential (mode 0600)")
	ttl := fs.Duration("session-ttl", time.Hour, "lifetime of each session (renewed before it ends; at most 8h)")
	verbose := fs.Bool("v", false, "log to stderr")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	o := mcp.ConnOptions{SessionTTL: *ttl}
	var conn *mcp.Conn
	switch {
	case *agent != "" && *rawURL == "" && *credFile == "":
		home, err := config.ResolveHome(getenv())
		if err != nil {
			return err
		}
		c := config.Config{Home: home}
		sock := c.ClientSocket() // run/elysian.sock, or run/ops.sock from before SPEC-0011
		if sock == "" {
			return fmt.Errorf("no local socket at %s: is the panel running here (ELYSIAN_HOME)?", c.SocketPath())
		}
		conn = mcp.LocalConn(sock, *agent, o)
	case *agent == "" && *rawURL != "" && *credFile != "":
		c, err := mcp.RemoteConn(*rawURL, *credFile, o)
		if err != nil {
			return err
		}
		conn = c
	default:
		return usageError{"usage: elysian mcp --agent NAME | elysian mcp --url https://… --credential-file FILE"}
	}
	level := slog.LevelError
	if *verbose {
		level = slog.LevelInfo
	}
	srv, err := mcp.New(mcp.Options{API: conn, Version: version.Version,
		Logger: slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return srv.Run(ctx, stdin, stdout)
}
