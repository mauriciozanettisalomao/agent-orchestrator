// Command orchestrator turns a plan of slices (drafted from a design document,
// or written by hand) into pull requests, one slice at a time.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
	"github.com/mauriciozanettisalomao/agent-orchestrator/orchestrator"
)

const usage = `usage: orchestrator <command> [flags]

commands:
  init    -github owner/name -reviewers login[,login] -preset go|node|python|none
          [-sdd path/to/design.md]
  split   [-force]   draft .orchestrator/plan.json and specs from the design document (needs sdd)
  run                do one unit of work (resume, revise, or implement the next slice)
  status             show every slice and its pull request
  retry   <id>       resume a slice stopped in needs_human
  reset   <id>       start a slice over: drop its worktree, local branch and pull request
                     (close the pull request on GitHub first)

every command takes -repo (default: current directory).
run needs ORCHESTRATOR_GITHUB_TOKEN (or GITHUB_TOKEN).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(command string, args []string) error {
	fs := flag.NewFlagSet(command, flag.ExitOnError)
	repo := fs.String("repo", ".", "path to the target repository")
	ghRepo := fs.String("github", "", "init: GitHub repository, owner/name")
	sdd := fs.String("sdd", "", "init: design document, relative to the repository (optional: only split needs it)")
	preset := fs.String("preset", "", "init: checks and tools for the repository's language: "+strings.Join(domain.PresetNames(), ", "))
	reviewers := fs.String("reviewers", "", "init: comma-separated GitHub logins whose reviews the agent acts on")
	force := fs.Bool("force", false, "split: replace an existing plan")
	positional, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	root, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	switch command {
	case "init":
		if err := orchestrator.Init(root, in.InitOptions{
			GitHubRepo: *ghRepo,
			SDD:        *sdd,
			Reviewers:  splitList(*reviewers),
			Preset:     *preset,
		}); err != nil {
			return err
		}
		if *preset == "none" {
			fmt.Println("config.json has no checks yet: add them (and the tools they need) before the first run")
		}
		return nil
	case "split":
		return orchestrator.Split(ctx, root, *force, os.Stdout, log)
	case "run":
		token := os.Getenv("ORCHESTRATOR_GITHUB_TOKEN")
		if token == "" {
			token = os.Getenv("GITHUB_TOKEN")
		}
		return orchestrator.Run(ctx, root, token, log)
	case "status":
		return orchestrator.Status(root, os.Stdout)
	case "retry":
		if len(positional) != 1 {
			return fmt.Errorf("retry takes one slice id, got %d: %q", len(positional), positional)
		}
		return orchestrator.Retry(root, positional[0])
	case "reset":
		if len(positional) != 1 {
			return fmt.Errorf("reset takes one slice id, got %d: %q", len(positional), positional)
		}
		return orchestrator.Reset(ctx, root, positional[0])
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", command)
	}
}

// parseInterspersed parses flags wherever they appear, so "retry 0.2a -repo x"
// works like "retry -repo x 0.2a". The flag package alone stops at the first
// non-flag argument. It returns the non-flag arguments in order.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}
