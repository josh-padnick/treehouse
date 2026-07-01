package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kunchenguid/treehouse/internal/config"
	"github.com/kunchenguid/treehouse/internal/git"
	"github.com/kunchenguid/treehouse/internal/pool"
	"github.com/kunchenguid/treehouse/internal/process"
	"github.com/kunchenguid/treehouse/internal/shell"
	"github.com/kunchenguid/treehouse/internal/ui"
)

var (
	getLease       bool
	getLeaseHolder string
	getBranch      string
	getSwitch      string
)

var getCmd = &cobra.Command{
	Use:   "get",
	Short: "Acquire a worktree from the pool and open a subshell",
	Long: `Acquire a worktree from the pool and open a subshell in it.

By default the worktree is handed to you in detached HEAD. Pass --branch/-b to
create a new branch at that HEAD and switch to it before handoff, or --switch to
check out an existing branch. Both are optional; without them the worktree stays
detached exactly as before. This is most useful when a script or agent drives
'treehouse get' and should land on a named branch atomically rather than risk
committing on a detached HEAD.

Pass --lease for a non-interactive, durable acquire: treehouse reserves the
worktree, marks it leased in its persistent state, and prints only the worktree's
absolute path to stdout (all banners go to stderr). A leased worktree is never
handed out by a later get and never removed by prune, even with no process
running inside it, until you release it with 'treehouse return <path>'.`,
	RunE: getRunE,
}

func init() {
	getCmd.Flags().BoolVar(&getLease, "lease", false, "Durably lease a worktree without opening a subshell; print only its path to stdout")
	getCmd.Flags().StringVar(&getLeaseHolder, "lease-holder", "", "Optional label recorded as the lease holder (defaults to $TREEHOUSE_LEASE_HOLDER)")
	getCmd.Flags().StringVarP(&getBranch, "branch", "b", "", "Create a new branch at the worktree HEAD and switch to it before handoff")
	getCmd.Flags().StringVar(&getSwitch, "switch", "", "Switch to an existing branch before handoff")
	getCmd.MarkFlagsMutuallyExclusive("branch", "switch")
	rootCmd.AddCommand(getCmd)
}

func getRunE(cmd *cobra.Command, args []string) error {
	repoRoot, err := git.FindRepoRoot()
	if err != nil {
		return fmt.Errorf("not in a git repository: %w", err)
	}

	cfg, err := config.Load(repoRoot)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	poolDir, err := config.ResolvePoolDir(repoRoot, cfg.Root)
	if err != nil {
		return fmt.Errorf("failed to resolve pool directory: %w", err)
	}

	if err := config.EnsureGitignore(filepath.Dir(poolDir)); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to update .gitignore: %v\n", err)
	}

	// Validate the requested branch before acquiring so a bad name or a missing
	// branch fails fast without churning a worktree in and out of the pool.
	if err := git.ValidateNewBranch(repoRoot, getBranch); err != nil {
		return err
	}
	if err := git.ValidateExistingBranch(repoRoot, getSwitch); err != nil {
		return err
	}

	if getLease {
		return getLeaseRunE(repoRoot, poolDir, cfg)
	}

	wtPath, err := pool.Acquire(repoRoot, poolDir, cfg.MaxTrees, cfg.Hooks.PostCreate)
	if err != nil {
		return err
	}

	if err := applyBranchSelection(poolDir, wtPath); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "🌳 Entered worktree at %s. Type 'exit' to return.\n", ui.PrettyPath(wtPath))

	env := []string{
		"TREEHOUSE_DIR=" + wtPath,
	}
	_, err = shell.Spawn(wtPath, env)

	// Subshell exited — handle return.
	//
	// When no branch was requested we detach immediately, matching the original
	// behavior. When a branch was requested we defer the detach until we know we
	// are actually returning the worktree, so that a worktree left dirty below
	// stays on its branch with the work-in-progress intact instead of being
	// stranded on a detached HEAD.
	branchSelected := getBranch != "" || getSwitch != ""
	if !branchSelected {
		if err := git.DetachWorktree(wtPath); err != nil {
			fmt.Fprintf(os.Stderr, "🌳 Warning: failed to detach worktree HEAD: %v\n", err)
		}
	}

	dirty, _ := git.IsDirty(wtPath)
	if dirty {
		fmt.Fprintf(os.Stderr, "🌳 Worktree has uncommitted changes.\n")

		ok, promptErr := ui.Confirm("Clean worktree and return to pool?", true)
		if promptErr != nil || !ok {
			fmt.Fprintln(os.Stderr, "🌳 Worktree left dirty. Use 'treehouse return --force' to clean it later.")
			return nil
		}
	}

	if branchSelected {
		if err := git.DetachWorktree(wtPath); err != nil {
			fmt.Fprintf(os.Stderr, "🌳 Warning: failed to detach worktree HEAD: %v\n", err)
		}
	}

	killLingeringProcesses(wtPath)

	if err := pool.Release(poolDir, wtPath); err != nil {
		fmt.Fprintf(os.Stderr, "🌳 Warning: failed to clean worktree: %v\n", err)
	} else {
		fmt.Fprintln(os.Stderr, "🌳 Worktree returned to pool.")
	}

	return nil
}

// getLeaseRunE performs a non-interactive, durable acquire. It reserves a
// worktree, marks it leased in persistent state, prints only the worktree path
// to stdout, and routes every human-facing message to stderr so that
// `path=$(treehouse get --lease)` works cleanly in scripts.
func getLeaseRunE(repoRoot, poolDir string, cfg config.Config) error {
	holder := getLeaseHolder
	if holder == "" {
		holder = os.Getenv("TREEHOUSE_LEASE_HOLDER")
	}

	wtPath, err := pool.AcquireLease(repoRoot, poolDir, cfg.MaxTrees, cfg.Hooks.PostCreate, holder)
	if err != nil {
		return err
	}

	if err := applyBranchSelection(poolDir, wtPath); err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "🌳 Leased worktree at %s. Run 'treehouse return %s' to release it.\n",
		ui.PrettyPath(wtPath), ui.PrettyPath(wtPath))
	// The bare path is the only thing on stdout, so callers can capture it.
	fmt.Fprintln(os.Stdout, wtPath)
	return nil
}

// applyBranchSelection creates (--branch/-b) or switches to (--switch) the
// requested branch on a freshly acquired worktree, turning the anonymous
// detached slot into named work before it is handed off. It is a no-op when
// neither flag is set. Banners go to stderr so lease mode keeps the worktree
// path as the sole stdout line. On failure it rolls the worktree back to the
// pool so a bad branch name never leaves a reserved or leased slot stranded.
func applyBranchSelection(poolDir, wtPath string) error {
	var err error
	switch {
	case getBranch != "":
		if err = git.CreateBranch(wtPath, getBranch); err == nil {
			fmt.Fprintf(os.Stderr, "🌳 Created and switched to new branch '%s'.\n", getBranch)
		}
	case getSwitch != "":
		if err = git.SwitchBranch(wtPath, getSwitch); err == nil {
			fmt.Fprintf(os.Stderr, "🌳 Switched to branch '%s'.\n", getSwitch)
		}
	default:
		return nil
	}
	if err != nil {
		if relErr := pool.Release(poolDir, wtPath); relErr != nil {
			fmt.Fprintf(os.Stderr, "🌳 Warning: failed to return worktree to pool after branch error: %v\n", relErr)
		}
		return err
	}
	return nil
}

// killLingeringProcesses terminates any process whose cwd is within the given
// worktree. Called before returning a worktree to the pool so detached tools
// (e.g. opencode servers that ignore SIGHUP) don't keep holding the worktree.
func killLingeringProcesses(wtPath string) {
	killed, err := process.TerminateWorktreeProcesses(wtPath, 2*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "🌳 Warning: failed to scan for lingering processes: %v\n", err)
		return
	}
	if len(killed) == 0 {
		return
	}
	names := make([]string, len(killed))
	for i, p := range killed {
		names[i] = p.String()
	}
	fmt.Fprintf(os.Stderr, "🌳 Terminated lingering processes: %s\n", strings.Join(names, ", "))
}
