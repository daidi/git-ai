package cmd

import (
	"bytes"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/gofrs/flock"
	"github.com/spf13/cobra"

	"github.com/daidi/git-ai/cli/internal/config"
	"github.com/daidi/git-ai/cli/internal/git"
	"github.com/daidi/git-ai/cli/internal/i18n"
	"github.com/daidi/git-ai/cli/internal/state"
)

//go:embed hooks/*
var hookTemplates embed.FS

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Initialize git-ai in the current repository",
	Long:  "Sets up composable Git hooks and private runtime state outside the repository.",
	RunE:  withHookLock(runInit),
}

func init() {
	rootCmd.AddCommand(initCmd)
}

// Linked worktrees share dispatchers. Keep this lock outside their removable
// runtime directories so an uninstall cannot invalidate a concurrent bind.
func withHookLock(run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		common, err := git.GetCommonGitDir()
		if err != nil {
			return err
		}
		path := state.NewManager(common).StateDir() + ".hooks.lock"
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		lock := flock.New(path)
		if err := lock.Lock(); err != nil {
			return err
		}
		defer func() { _ = lock.Unlock() }()
		return run(cmd, args)
	}
}

func runInit(cmd *cobra.Command, args []string) error {
	repoRoot := GetGitRoot()
	gitDir, err := git.GetGitDir()
	if err != nil {
		return fmt.Errorf("find .git dir: %w", err)
	}

	Printf("%s", i18n.Sprintf("init.start", repoRoot))

	type hookTarget struct {
		name string
		path string
	}
	targets := make([]hookTarget, 0, 2)
	for _, hookName := range []string{"post-commit", "pre-push"} {
		hookPath, resolveErr := git.GetHookPath(hookName)
		if resolveErr != nil {
			return fmt.Errorf("resolve %s hook: %w", hookName, resolveErr)
		}
		repositoryScoped, scopeErr := git.IsRepositoryScopedHookPath(hookPath)
		if scopeErr != nil {
			return fmt.Errorf("validate %s hook path: %w", hookName, scopeErr)
		}
		if !repositoryScoped {
			return fmt.Errorf("refusing to modify %s outside this repository's Git metadata: %s", hookName, hookPath)
		}
		targets = append(targets, hookTarget{name: hookName, path: hookPath})
	}

	// Runtime state belongs to the application cache, never the worktree.
	mgr := state.NewManager(gitDir)
	if err := mgr.EnsureDir(); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	Printf("%s", i18n.Sprintf("init.created_state", mgr.StateDir()))

	// Initialize the external state snapshot.
	if err := mgr.Reset(); err != nil {
		return fmt.Errorf("init state: %w", err)
	}
	Printf("%s", i18n.T("init.state_json"))

	// Install hook dispatchers without discarding existing user hooks.
	for _, target := range targets {
		backedUp, err := installHook(target.name, target.path)
		if err != nil {
			return err
		}
		if backedUp {
			Printf("%s", i18n.Sprintf("init.backed_up", target.name, target.name))
		}
		Printf("%s", i18n.Sprintf("init.installed", target.name))
	}

	// 5. Push authentication detection.
	ok, reason := git.CanPushSilently("origin")
	if !ok {
		Printf("%s", i18n.Sprintf("init.ssh_warn", reason))
		Printf("%s", i18n.T("init.ssh_block"))
		if git.IsSSHRemote("origin") {
			Printf("%s", i18n.T("init.ssh_hint"))
		} else {
			Printf("%s", i18n.Sprintf("init.https_hint", git.CredentialHelperHint()))
		}

		// Store the repository override in .git/config, never in the worktree.
		_ = config.SetLocal(repoRoot, "push_policy", "block")
	}

	// 6. Summary.
	Printf("%s", i18n.T("init.done"))
	Printf("%s", i18n.T("init.next"))
	Printf("%s", i18n.T("init.step1"))
	Printf("%s", i18n.T("init.step2"))
	Printf("%s", i18n.T("init.step3"))
	Printf("%s", i18n.T("init.step4"))
	Printf("\n")

	return nil
}

func installHook(hookName, hookPath string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(hookPath), 0o755); err != nil {
		return false, fmt.Errorf("create hooks dir: %w", err)
	}
	content, err := renderHook(hookName)
	if err != nil {
		return false, err
	}

	backupPath := hookPath + ".git-ai.backup"
	current, readErr := os.ReadFile(hookPath)
	isOurs := readErr == nil && isManagedHook(current, hookName)
	if readErr != nil && !os.IsNotExist(readErr) {
		return false, fmt.Errorf("read %s hook: %w", hookName, readErr)
	}

	if isOurs {
		return false, updateManagedHook(hookPath, content, true)
	}

	backedUp := false
	if readErr == nil {
		if _, err := os.Stat(backupPath); err == nil {
			return false, fmt.Errorf("refusing to replace %s hook: both a user hook and %s already exist", hookName, backupPath)
		} else if !os.IsNotExist(err) {
			return false, err
		}
		if err := os.Rename(hookPath, backupPath); err != nil {
			return false, fmt.Errorf("backup %s hook: %w", hookName, err)
		}
		backedUp = true
	}
	if err := writeHookAtomic(hookPath, content); err != nil {
		if backedUp {
			_ = os.Rename(backupPath, hookPath)
		}
		return false, fmt.Errorf("write %s hook: %w", hookName, err)
	}
	return backedUp, nil
}

// Keep a selected symlink (for example a package-manager launcher) stable across upgrades.
func renderHook(name string) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate polisher executable: %w", err)
	}
	if selected := os.Args[0]; filepath.IsAbs(selected) {
		selectedInfo, selectedErr := os.Stat(selected)
		runningInfo, runningErr := os.Stat(executable)
		if selectedErr == nil && runningErr == nil && os.SameFile(selectedInfo, runningInfo) {
			executable = selected
		}
	}
	return renderHookForExecutable(name, executable)
}

func renderHookForExecutable(name, executable string) ([]byte, error) {
	template, err := hookTemplates.ReadFile("hooks/" + name)
	if err != nil {
		return nil, fmt.Errorf("read hook template %s: %w", name, err)
	}
	// Git for Windows runs hooks through sh. Quote the entire absolute path
	// as a shell literal, including embedded quotes, spaces and dollar signs.
	quoted := "'" + strings.ReplaceAll(filepath.ToSlash(executable), "'", "'\\''") + "'"
	return bytes.Replace(template, []byte("__POLISHER_EXECUTABLE__"), []byte(quoted), 1), nil
}

func updateManagedHook(path string, desired []byte, migrateLegacyBackup bool) error {
	backup := path + ".git-ai.backup"
	if _, err := os.Lstat(backup); os.IsNotExist(err) && migrateLegacyBackup {
		legacy := path + ".backup"
		if _, err := os.Lstat(legacy); err == nil {
			if err := os.Rename(legacy, backup); err != nil {
				return fmt.Errorf("migrate hook backup: %w", err)
			}
		}
	}
	return writeHookAtomic(path, desired)
}

// Rebind only our existing dispatchers. Unlike init this does not claim user
// hooks, enable a new repository, reset state or change repository settings.
func bindManagedHooks() error {
	for _, name := range []string{"post-commit", "pre-push"} {
		path, err := git.GetHookPath(name)
		if err != nil {
			return err
		}
		scoped, err := git.IsRepositoryScopedHookPath(path)
		if err != nil {
			return err
		}
		if !scoped {
			continue
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
			continue
		}
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !isManagedHook(current, name) {
			continue
		}
		desired, err := renderHook(name)
		if err != nil {
			return err
		}
		if bytes.Equal(current, desired) {
			continue
		}
		legacy := !bytes.Contains(current, []byte("# git-ai managed hook:"))
		if err := updateManagedHook(path, desired, legacy); err != nil {
			return err
		}
	}
	return nil
}

func isManagedHook(content []byte, hookName string) bool {
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")
	newMarker := "# git-ai managed hook: " + hookName + "\n# Installed by `git-ai init`. Re-run init to update this dispatcher.\n"
	legacyMarker := "# git-ai " + hookName + " hook\n# Installed by `git-ai init`. Do not edit"
	body, ok := strings.CutPrefix(normalized, "#!/bin/sh\n")
	return ok && (strings.HasPrefix(body, newMarker) || strings.HasPrefix(body, legacyMarker))
}

func writeHookAtomic(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".git-ai-hook-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = tmp.Close(); _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o755); err != nil {
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
