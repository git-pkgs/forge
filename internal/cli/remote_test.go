package cli

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"testing"
)

func newRemoteTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")

	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "remote", "add", "origin", "https://github.com/me/repo.git")
	mustGit(t, dir, "remote", "add", "upstream", "https://github.com/owner/repo.git")
	t.Chdir(dir)
	return dir
}

func runRemoteCmd(t *testing.T, args ...string) error {
	t.Helper()
	resetCmd(rootCmd)
	t.Cleanup(func() {
		resetCmd(rootCmd)
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	})
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs(append([]string{"remote"}, args...))
	return rootCmd.Execute()
}

func localForgeRemote(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "config", "--local", "--get", "forge.remote")
	cmd.Dir = dir
	out, _ := cmd.Output() // exit status 1 means the key is unset
	return strings.TrimSpace(string(out))
}

func TestRemoteSetDefaultSavesTheChoiceLocally(t *testing.T) {
	dir := newRemoteTestRepo(t)

	if err := runRemoteCmd(t, "set-default", "upstream"); err != nil {
		t.Fatalf("remote set-default: %v", err)
	}
	if got := localForgeRemote(t, dir); got != "upstream" {
		t.Errorf("forge.remote = %q, want upstream", got)
	}

	// Choosing again replaces it.
	if err := runRemoteCmd(t, "set-default", "origin"); err != nil {
		t.Fatalf("remote set-default: %v", err)
	}
	if got := localForgeRemote(t, dir); got != "origin" {
		t.Errorf("forge.remote = %q, want origin", got)
	}
}

func TestRemoteSetDefaultRejectsAnUnknownRemote(t *testing.T) {
	dir := newRemoteTestRepo(t)
	mustGit(t, dir, "config", "--local", "forge.remote", "origin")

	err := runRemoteCmd(t, "set-default", "nope")
	if err == nil || !strings.Contains(err.Error(), `no remote named "nope"`) {
		t.Fatalf("error = %v, want it to name the missing remote", err)
	}
	if got := localForgeRemote(t, dir); got != "origin" {
		t.Errorf("forge.remote = %q after a failed set-default, want origin kept", got)
	}
}

func TestRemoteSetDefaultNeedsAName(t *testing.T) {
	newRemoteTestRepo(t)
	if err := runRemoteCmd(t, "set-default"); err == nil {
		t.Fatal("expected an error when no remote is given")
	}
}

func TestRemoteSetDefaultUnset(t *testing.T) {
	dir := newRemoteTestRepo(t)
	mustGit(t, dir, "config", "--local", "forge.remote", "upstream")

	if err := runRemoteCmd(t, "set-default", "--unset"); err != nil {
		t.Fatalf("remote set-default --unset: %v", err)
	}
	if got := localForgeRemote(t, dir); got != "" {
		t.Errorf("forge.remote = %q after --unset, want it cleared", got)
	}

	// Clearing when nothing is set is not an error.
	if err := runRemoteCmd(t, "set-default", "--unset"); err != nil {
		t.Errorf("--unset with nothing set: %v", err)
	}
}

func TestRemoteSetDefaultUnsetTakesNoName(t *testing.T) {
	newRemoteTestRepo(t)
	if err := runRemoteCmd(t, "set-default", "--unset", "upstream"); err == nil {
		t.Fatal("expected an error when --unset is given a remote name")
	}
}

func TestRemoteSetDefaultCompletesRemoteNames(t *testing.T) {
	newRemoteTestRepo(t)
	resetCmd(rootCmd)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(io.Discard)
	t.Cleanup(func() { resetCmd(rootCmd); rootCmd.SetArgs(nil); rootCmd.SetOut(nil); rootCmd.SetErr(nil) })
	rootCmd.SetArgs([]string{"__complete", "remote", "set-default", "up"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("__complete: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if got := lines[len(lines)-1]; got != ":4" {
		t.Errorf("directive = %q, want :4 (no file completion)", got)
	}
	var got []string
	for _, l := range lines[:len(lines)-1] {
		if l != "" && !strings.HasPrefix(l, "Completion ended") {
			got = append(got, strings.SplitN(l, "\t", 2)[0])
		}
	}
	if strings.Join(got, ",") != "upstream" {
		t.Errorf("completions = %v, want [upstream]", got)
	}
}
