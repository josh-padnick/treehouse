package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoRootFromCommonGitDirHandlesForwardSlashPath(t *testing.T) {
	root, ok := repoRootFromCommonGitDir("C:/Users/runner/AppData/Local/Temp/repo/.git")
	if !ok {
		t.Fatal("expected .git common dir to resolve to a repo root")
	}

	want := filepath.Clean(filepath.FromSlash("C:/Users/runner/AppData/Local/Temp/repo"))
	if root != want {
		t.Fatalf("expected repo root %q, got %q", want, root)
	}
}

func TestGetDefaultBranchFromDetachedLinkedWorktreeUsesMainRepoHead(t *testing.T) {
	base := t.TempDir()
	repoDir := filepath.Join(base, "repo")
	wtPath := filepath.Join(base, "worktree")

	mustGit(t, "", "init", "--initial-branch=main", repoDir)
	mustGit(t, repoDir, "config", "user.email", "test@test.com")
	mustGit(t, repoDir, "config", "user.name", "Test")
	mustGit(t, repoDir, "config", "init.defaultBranch", "wrong")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repoDir, "add", ".")
	mustGit(t, repoDir, "commit", "-m", "initial")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtPath, "main")

	branch, err := GetDefaultBranch(wtPath)
	if err != nil {
		t.Fatalf("GetDefaultBranch failed: %v", err)
	}
	if branch != "main" {
		t.Fatalf("expected default branch main from main repo HEAD, got %q", branch)
	}
}

func TestFindMainRepoRootFromLinkedWorktree(t *testing.T) {
	base := t.TempDir()
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(base, "repo")
	wtPath := filepath.Join(base, "worktree")

	mustGit(t, "", "init", "--initial-branch=main", repoDir)
	mustGit(t, repoDir, "config", "user.email", "test@test.com")
	mustGit(t, repoDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repoDir, "add", ".")
	mustGit(t, repoDir, "commit", "-m", "initial")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtPath, "main")

	mainRoot, err := FindMainRepoRootFrom(wtPath)
	if err != nil {
		t.Fatalf("FindMainRepoRootFrom failed: %v", err)
	}
	if mainRoot != repoDir {
		t.Fatalf("expected main repo root %s, got %s", repoDir, mainRoot)
	}
}

func TestRemoveCleanWorktreeRejectsDirtyWorktree(t *testing.T) {
	base := t.TempDir()
	repoDir := filepath.Join(base, "repo")
	wtPath := filepath.Join(base, "worktree")

	mustGit(t, "", "init", "--initial-branch=main", repoDir)
	mustGit(t, repoDir, "config", "user.email", "test@test.com")
	mustGit(t, repoDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repoDir, "add", ".")
	mustGit(t, repoDir, "commit", "-m", "initial")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtPath, "main")

	dirtyPath := filepath.Join(wtPath, "uncommitted.txt")
	if err := os.WriteFile(dirtyPath, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RemoveCleanWorktree(repoDir, wtPath); err == nil {
		t.Fatal("expected clean worktree removal to reject dirty worktree")
	}
	if _, err := os.Stat(dirtyPath); err != nil {
		t.Fatalf("expected dirty worktree to remain: %v", err)
	}
}

func TestValidateNewBranchRejectsInvalidName(t *testing.T) {
	repoDir := setupGitTestRepo(t)
	if err := ValidateNewBranch(repoDir, "bad name"); err == nil {
		t.Fatal("expected invalid branch name to be rejected")
	}
}

func TestValidateNewBranchRejectsExistingBranch(t *testing.T) {
	repoDir := setupGitTestRepo(t)
	mustGit(t, repoDir, "branch", "agent-home")

	err := ValidateNewBranch(repoDir, "agent-home")
	if err == nil {
		t.Fatal("expected existing branch to be rejected")
	}
	if !strings.Contains(err.Error(), `branch "agent-home" already exists`) {
		t.Fatalf("expected existing branch error, got %v", err)
	}
}

func TestValidateNewBranchAllowsFreshName(t *testing.T) {
	repoDir := setupGitTestRepo(t)
	if err := ValidateNewBranch(repoDir, "agent-home"); err != nil {
		t.Fatalf("expected fresh branch name to be allowed, got %v", err)
	}
}

func TestValidateExistingBranchRejectsMissingBranch(t *testing.T) {
	repoDir := setupGitTestRepo(t)
	err := ValidateExistingBranch(repoDir, "nope")
	if err == nil {
		t.Fatal("expected missing branch to be rejected")
	}
	if !strings.Contains(err.Error(), `branch "nope" does not exist`) {
		t.Fatalf("expected missing branch error, got %v", err)
	}
}

func TestValidateExistingBranchAllowsLocalBranch(t *testing.T) {
	repoDir := setupGitTestRepo(t)
	mustGit(t, repoDir, "branch", "feature")
	if err := ValidateExistingBranch(repoDir, "feature"); err != nil {
		t.Fatalf("expected existing branch to be allowed, got %v", err)
	}
}

func TestCreateBranchCreatesBranchAtCurrentHead(t *testing.T) {
	base := t.TempDir()
	repoDir := setupGitTestRepoInDir(t, filepath.Join(base, "repo"))
	wtPath := filepath.Join(base, "worktree")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtPath, "main")
	want := mustGitOutput(t, wtPath, "rev-parse", "HEAD")

	if err := CreateBranch(wtPath, "agent-home"); err != nil {
		t.Fatalf("CreateBranch failed: %v", err)
	}

	if branch := CurrentBranch(wtPath); branch != "agent-home" {
		t.Fatalf("expected branch agent-home, got %q", branch)
	}
	if got := mustGitOutput(t, wtPath, "rev-parse", "HEAD"); got != want {
		t.Fatalf("expected branch at %s, got %s", want, got)
	}
}

func TestSwitchBranchChecksOutExistingBranch(t *testing.T) {
	base := t.TempDir()
	repoDir := setupGitTestRepoInDir(t, filepath.Join(base, "repo"))
	mustGit(t, repoDir, "branch", "feature")
	wtPath := filepath.Join(base, "worktree")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtPath, "main")

	if err := SwitchBranch(wtPath, "feature"); err != nil {
		t.Fatalf("SwitchBranch failed: %v", err)
	}
	if branch := CurrentBranch(wtPath); branch != "feature" {
		t.Fatalf("expected branch feature, got %q", branch)
	}
}

func TestCurrentBranchEmptyWhenDetached(t *testing.T) {
	base := t.TempDir()
	repoDir := setupGitTestRepoInDir(t, filepath.Join(base, "repo"))
	wtPath := filepath.Join(base, "worktree")
	mustGit(t, repoDir, "worktree", "add", "--detach", wtPath, "main")

	if branch := CurrentBranch(wtPath); branch != "" {
		t.Fatalf("expected empty branch for detached HEAD, got %q", branch)
	}
}

func setupGitTestRepo(t *testing.T) string {
	t.Helper()
	return setupGitTestRepoInDir(t, filepath.Join(t.TempDir(), "repo"))
}

func setupGitTestRepoInDir(t *testing.T, repoDir string) string {
	t.Helper()
	mustGit(t, "", "init", "--initial-branch=main", repoDir)
	mustGit(t, repoDir, "config", "user.email", "test@test.com")
	mustGit(t, repoDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repoDir, "add", ".")
	mustGit(t, repoDir, "commit", "-m", "initial")
	return repoDir
}

func mustGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func mustGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}
