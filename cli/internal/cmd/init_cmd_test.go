package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHookPreservesUserHookThatInvokesGitAI(t *testing.T) {
	dir := t.TempDir()
	hookPath := filepath.Join(dir, "post-commit")
	userHook := []byte("#!/bin/sh\ngit-ai hook post-commit\necho user-hook\n")
	if err := os.WriteFile(hookPath, userHook, 0o755); err != nil {
		t.Fatal(err)
	}

	backedUp, err := installHook("post-commit", hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if !backedUp {
		t.Fatal("user hook was mistaken for a managed hook")
	}
	backup, err := os.ReadFile(hookPath + ".git-ai.backup")
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != string(userHook) {
		t.Fatalf("backup = %q, want %q", backup, userHook)
	}

	backedUp, err = installHook("post-commit", hookPath)
	if err != nil || backedUp {
		t.Fatalf("managed hook reinstall = backedUp %t, error %v", backedUp, err)
	}
}

func TestManagedHookDetectionSupportsLegacyHeaderOnly(t *testing.T) {
	legacy := []byte("#!/bin/sh\n# git-ai pre-push hook\n# Installed by `git-ai init`. Do not edit — re-run `git-ai init` to reinstall.\ngit-ai hook pre-push\n")
	if !isManagedHook(legacy, "pre-push") {
		t.Fatal("legacy managed hook was not recognized")
	}
	user := []byte("#!/bin/sh\n# user wrapper\ngit-ai hook pre-push\n")
	if isManagedHook(user, "pre-push") {
		t.Fatal("user hook invocation was claimed as managed")
	}
}

func TestRunInitRejectsWorktreeHooksBeforeWritingAnything(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		command := exec.Command("git", args...)
		command.Dir = repo
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
	run("init", "-b", "main")
	run("config", "--local", "core.hooksPath", ".githooks")
	t.Chdir(repo)
	runtimeRoot := filepath.Join(t.TempDir(), "application-cache")
	t.Setenv("GIT_AI_STATE_DIR", runtimeRoot)
	previousRoot := gitRoot
	gitRoot = repo
	t.Cleanup(func() { gitRoot = previousRoot })

	if err := runInit(nil, nil); err == nil || !strings.Contains(err.Error(), "outside this repository's Git metadata") {
		t.Fatalf("runInit error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".githooks")); !os.IsNotExist(err) {
		t.Fatalf("worktree hook directory was created: %v", err)
	}
	if _, err := os.Stat(runtimeRoot); !os.IsNotExist(err) {
		t.Fatalf("external state was created before hook preflight completed: %v", err)
	}
}

func TestPinnedHookExecution(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("Git shell unavailable")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_AI_INTERNAL", "false")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	polisher := filepath.Join(dir, "selected polisher's $cli")
	write(filepath.Join(dir, "git-ai"), "#!/bin/sh\ntouch wrong-cli\n")
	write(polisher, "#!/bin/sh\nprintf '%s\\n' \"$@\" > selected-args\nif [ \"$2\" = pre-push ]; then cat > selected-input; exit 75; fi\n")
	for _, name := range []string{"post-commit", "pre-push"} {
		body, err := renderHookForExecutable(name, polisher)
		if err != nil {
			t.Fatal(err)
		}
		write(name, string(body))
		write(name+".git-ai.backup", "#!/bin/sh\nif [ \"$#\" -gt 0 ]; then cat > backup-input; fi\n")
		command := exec.Command(sh, name)
		expected := "hook\n" + name + "\n"
		if name == "pre-push" {
			command.Args = append(command.Args, "origin", "remote with spaces")
			command.Stdin = strings.NewReader("ref update\n")
			expected += "origin\nremote with spaces\n"
		}
		out, runErr := command.CombinedOutput()
		if name == "pre-push" {
			if command.ProcessState.ExitCode() != 1 {
				t.Fatalf("pre-push failed to block: %v %s", runErr, out)
			}
			for _, file := range []string{"selected-input", "backup-input"} {
				content, err := os.ReadFile(file)
				if err != nil || string(content) != "ref update\n" {
					t.Fatalf("%s: %q, %v", file, content, err)
				}
			}
		} else if runErr != nil {
			t.Fatalf("post-commit: %v: %s", runErr, out)
		}
		args, err := os.ReadFile("selected-args")
		if err != nil || string(args) != expected {
			t.Fatalf("selected CLI received %q, %v", args, err)
		}
	}
	if err := os.Remove(polisher); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"post-commit", "pre-push"} {
		if out, err := exec.Command(sh, name).CombinedOutput(); err != nil {
			t.Fatalf("missing pinned path: %v: %s", err, out)
		}
	}
	if _, err := os.Stat("wrong-cli"); !os.IsNotExist(err) {
		t.Fatalf("unexpected PATH lookup: %v", err)
	}
}

func TestBindOnlyPreviouslyManagedHooks(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := bindManagedHooks(); err != nil {
		t.Fatal(err)
	}
	post := filepath.Join(".git", "hooks", "post-commit")
	if _, err := os.Stat(post); !os.IsNotExist(err) {
		t.Fatalf("new repo was initialized: %v", err)
	}
	legacy := "#!/bin/sh\n# git-ai post-commit hook\n# Installed by `git-ai init`. Do not edit\ngit-ai hook post-commit\n"
	user := "#!/bin/sh\n# git-ai managed hook: pre-push\n# Installed by another tool\necho custom hook\n"
	push := filepath.Join(".git", "hooks", "pre-push")
	for path, body := range map[string]string{post: legacy, post + ".backup": user, push: user} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if err := bindManagedHooks(); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := renderHook("post-commit")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{post: string(expected), post + ".git-ai.backup": user, push: user} {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != want {
			t.Errorf("incorrect binding/backup at %s: %v", path, err)
		}
	}
}
