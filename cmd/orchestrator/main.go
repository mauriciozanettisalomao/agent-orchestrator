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
	"time"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/checkrun"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/claude"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/filestore"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/gitcli"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/adapter/out/githubapi"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/in"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/service"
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
		initializer := service.NewInitializer(service.WithConfigStorer(filestore.NewConfigStore(root)))
		if err := initializer.Init(ctx, in.InitOptions{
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
		// The coder and the design document need the config; the splitter
		// loads it again under the lock.
		configs := filestore.NewConfigStore(root)
		cfg, err := configs.Load()
		if err != nil {
			return err
		}
		splitter := service.NewSplitter(
			service.WithRoot(root),
			service.WithLocker(filestore.NewRunLock(root)),
			service.WithConfigStorer(configs),
			service.WithDocumentReader(filestore.NewDocumentStore(root, cfg.SDD)),
			service.WithPlanReader(filestore.NewPlanStore(root)),
			service.WithLogStorer(filestore.NewLogStore(root)),
			service.WithCoder(newCoder(cfg)),
			service.WithRepoManager(gitcli.New(root)),
			service.WithLogger(log),
		)
		res, err := splitter.Split(ctx, *force)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "%s\n\nDrafted %d slices (cost $%.2f). Review .orchestrator/plan.json and .orchestrator/specs/, then commit and push them to %s before `run`.\n",
			res.Reply, res.Slices, res.CostUSD, res.BaseBranch)
		return nil
	case "run":
		token := os.Getenv("ORCHESTRATOR_GITHUB_TOKEN")
		if token == "" {
			token = os.Getenv("GITHUB_TOKEN")
		}
		// The coder, the check runner, GitHub and the design document need
		// the config; the runner loads it again under the lock.
		configs := filestore.NewConfigStore(root)
		cfg, err := configs.Load()
		if err != nil {
			return err
		}
		gh, err := githubapi.New(cfg.GitHubRepo, token)
		if err != nil {
			return err
		}
		runner := service.NewRunner(
			service.WithRoot(root),
			service.WithLocker(filestore.NewRunLock(root)),
			service.WithConfigStorer(configs),
			service.WithCheckRunner(checkrun.New(checkrun.WithTimeout(time.Duration(cfg.CheckTimeoutMinutes)*time.Minute))),
			service.WithPlanReader(filestore.NewPlanStore(root)),
			service.WithStateStorer(filestore.NewStateStore(root)),
			service.WithDocumentReader(filestore.NewDocumentStore(root, cfg.SDD)),
			service.WithLogStorer(filestore.NewLogStore(root)),
			service.WithWorktreer(filestore.NewWorktrees(root)),
			service.WithRepoManager(gitcli.New(root)),
			service.WithPullRequester(gh),
			service.WithCoder(newCoder(cfg)),
			service.WithLogger(log),
		)
		return runner.Run(ctx)
	case "status":
		return status(filestore.NewPlanStore(root), filestore.NewStateStore(root), os.Stdout)
	case "retry":
		if len(positional) != 1 {
			return fmt.Errorf("retry takes one slice id, got %d: %q", len(positional), positional)
		}
		retrier := service.NewRetrier(
			service.WithLocker(filestore.NewRunLock(root)),
			service.WithStateStorer(filestore.NewStateStore(root)),
		)
		return retrier.Retry(ctx, positional[0])
	case "reset":
		if len(positional) != 1 {
			return fmt.Errorf("reset takes one slice id, got %d: %q", len(positional), positional)
		}
		resetter := service.NewResetter(
			service.WithLocker(filestore.NewRunLock(root)),
			service.WithStateStorer(filestore.NewStateStore(root)),
			service.WithWorktreer(filestore.NewWorktrees(root)),
			service.WithRepoManager(gitcli.New(root)),
		)
		return resetter.Reset(ctx, positional[0])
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

// newCoder builds the coding agent from the config. The services set the
// allowed tools on each request: split and run allow different ones.
func newCoder(cfg domain.Config) *claude.Claude {
	return claude.New(
		claude.WithBinary(cfg.Agent.Binary),
		claude.WithModel(cfg.Agent.Model),
		claude.WithMaxBudgetUSD(cfg.Agent.MaxBudgetUSD),
		claude.WithTimeout(time.Duration(cfg.Agent.TimeoutMinutes)*time.Minute),
		claude.WithIdleTimeout(time.Duration(cfg.Agent.IdleTimeoutMinutes)*time.Minute),
	)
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
