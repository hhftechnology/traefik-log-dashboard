package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/model"
	"github.com/joho/godotenv"
)

// Exit statuses.
const (
	exitOK = 0
	// exitConfig: the configuration or a secret file can't be used.
	exitConfig = 1
	// exitAgent: the agent refuses this CLI, for its version or its token.
	exitAgent = 2
)

func main() {
	// Load .env file if exists
	_ = godotenv.Load()
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, runProgram))
}

// say writes one message; a failed write to stdout or stderr has nowhere
// else to go.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// runProgram runs the terminal UI and returns its last model.
func runProgram(m model.Model) (model.Model, error) {
	p := tea.NewProgram(
		m,
		tea.WithAltScreen(),
		tea.WithMouseCellMotion(),
	)
	final, err := p.Run()
	if fm, ok := final.(model.Model); ok {
		return fm, err
	}
	return m, err
}

// run is main without the process: it returns the exit status. runTUI
// runs the terminal UI.
func run(args []string, stdout, stderr io.Writer, runTUI func(model.Model) (model.Model, error)) int {
	// "version" is also a subcommand, so a script or an image check can ask
	// for it the same way as from the agent and the dashboard.
	if len(args) > 0 && args[0] == "version" {
		args = append([]string{"--version"}, args[1:]...)
	}
	// CLI flags. An empty string flag means "not provided", so we only
	// override the environment when the user actually passed a value. The
	// token has no flag, so it never appears in argv or shell history.
	fs := flag.NewFlagSet("traefik-log-dashboard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	url := fs.String("url", "", "Agent URL (overrides AGENT_URL env)")
	demo := fs.Bool("demo", false, "Start in demo mode")
	file := fs.String("file", "", "Read the access log from this file instead of the agent (and ERROR_LOG_PATH when set)")
	tokenFile := fs.String("token-file", "", "File holding the agent token (overrides AGENT_TOKEN_FILE env)")
	showVersion := fs.Bool("version", false, "Print the version, source revision and agent API version, and exit")
	asJSON := fs.Bool("json", false, "With --version, print the version as JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitConfig
	}

	if *showVersion {
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(buildinfo.Get())
		} else {
			say(stdout, "traefik-log-dashboard %s\n", buildinfo.Get())
		}
		return exitOK
	}

	// Load configuration from environment variables / defaults.
	cfg, err := config.Load()
	if err != nil {
		say(stderr, "Error loading configuration: %v\n", err)
		return exitConfig
	}
	if *url != "" {
		cfg.AgentURL = *url
	}
	if *demo {
		cfg.DemoMode = true
	}
	if *file != "" {
		cfg.AccessLogPath = *file
		cfg.FileMode = true
	}
	if *tokenFile != "" {
		cfg.TokenFile = *tokenFile
	}

	// Re-validate after flag overrides so we catch an invalid combination
	// early (e.g., the user wiped AgentURL with an empty --url="").
	if err := cfg.Validate(); err != nil {
		say(stderr, "Invalid configuration: %v\n", err)
		return exitConfig
	}
	if err := cfg.ReadSecrets(); err != nil {
		say(stderr, "Invalid configuration: %v\n", err)
		return exitConfig
	}
	agent, err := agentclient.New(model.AgentOptions(cfg))
	if err != nil {
		say(stderr, "Invalid configuration: %v\n", err)
		return exitConfig
	}

	m := model.New(cfg, agent)

	// Check the agent before the UI starts. An agent that refuses this CLI
	// stops it here; one that can't be reached yet is checked again on
	// the first fetch, and r retries. Demo and file modes never contact
	// the agent.
	if !cfg.DemoMode && !cfg.FileMode {
		_, err := agent.Handshake(context.Background(), buildinfo.Get().Version)
		var ie *agentclient.IncompatibleError
		switch {
		case errors.As(err, &ie) || errors.Is(err, agentclient.ErrCredentialRejected):
			say(stderr, "traefik-log-dashboard: %v\n", err)
			return exitAgent
		case err != nil:
			m = m.WithPendingHandshake(err)
		}
	}

	final, err := runTUI(m)
	if err != nil {
		say(stderr, "Error running program: %v\n", err)
		return exitConfig
	}
	if err := final.Fatal(); err != nil {
		say(stderr, "traefik-log-dashboard: %v\n", err)
		return exitAgent
	}
	return exitOK
}
