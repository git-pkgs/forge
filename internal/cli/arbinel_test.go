package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	forges "github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

type arbinelMock struct {
	mockForge
	conflicts *forges.PRConflicts
	resolved  *forges.ResolvePRConflictsOpts
	scans     []forges.PackageScan
	scanErr   error
	scanned   []string
	changeID  string
}

func (m *arbinelMock) MoveIssue(_ context.Context, _, _ string, number int, owner, repo string) (*forges.MovedIssue, error) {
	return &forges.MovedIssue{Owner: owner, Repo: repo, Number: number + 1, HTMLURL: "https://x.test/i"}, nil
}

func (m *arbinelMock) GetPRConflicts(context.Context, string, string, int) (*forges.PRConflicts, error) {
	return m.conflicts, nil
}

func (m *arbinelMock) ResolvePRConflicts(_ context.Context, _, _ string, _ int, opts forges.ResolvePRConflictsOpts) (string, error) {
	m.resolved = &opts
	return "merge", nil
}

func (m *arbinelMock) GetPagesStatus(context.Context, string, string) (*forges.PagesStatus, error) {
	return &forges.PagesStatus{Build: "succeeded", DeployKeyRequired: true}, nil
}

func (m *arbinelMock) GetPagesLog(context.Context, string, string) (string, error) {
	return "built\n", nil
}

func (m *arbinelMock) ListPackageScans(_ context.Context, owner, packageType, name, version string) ([]forges.PackageScan, error) {
	m.scanned = []string{owner, packageType, name, version}
	return m.scans, m.scanErr
}

func (m *arbinelMock) GetChangeID(context.Context, string, string, string) (string, error) {
	return m.changeID, nil
}

func runWith(t *testing.T, f forges.Forge, cmd *cobra.Command, args ...string) (string, error) {
	t.Helper()
	resolve.SetTestForge(f, "owner", "repo", "")
	t.Cleanup(resolve.ResetTestForge)
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	cmd.SetArgs(args)
	return captureStdout(t, cmd.Execute)
}

func testConflicts() *forges.PRConflicts {
	return &forges.PRConflicts{
		HeadSHA: "head1", BaseSHA: "base1", Resolvable: true,
		Files: []forges.PRConflictFile{
			{Path: "a.txt", Kind: "text", MarkerSize: 8, Segments: []forges.PRConflictSegment{
				{Context: "top\n"},
				{Conflict: &forges.PRConflictHunk{Ours: "ours\n", Base: "", Theirs: "theirs"}},
			}},
			{Path: "b.txt", Kind: "text", Segments: []forges.PRConflictSegment{
				{Conflict: &forges.PRConflictHunk{Ours: "bo\n", Base: "bb\n", Theirs: "bt\n"}},
			}},
		},
	}
}

func TestPRConflicts(t *testing.T) {
	m := &arbinelMock{conflicts: testConflicts()}
	out, err := runWith(t, m, prConflictsCmd(), "4")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"head1", "base1", "a.txt", "b.txt"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}

	out, err = runWith(t, m, prConflictsCmd(), "4", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := "top\n<<<<<<<< head\nours\n|||||||| ancestor\n========\ntheirs\n>>>>>>>> base\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	if _, err := runWith(t, m, prConflictsCmd(), "4", "c.txt"); err == nil || err.Error() != "c.txt has no conflict" {
		t.Errorf("err = %v", err)
	}
}

func TestRenderConflictFileLineEndings(t *testing.T) {
	hunk := func(ours, base, theirs string) forges.PRConflictSegment {
		return forges.PRConflictSegment{Conflict: &forges.PRConflictHunk{Ours: ours, Base: base, Theirs: theirs}}
	}
	// The expected output is what git merge-file --diff3 writes.
	tests := []struct {
		name     string
		segments []forges.PRConflictSegment
		want     string
	}{
		{
			"crlf",
			[]forges.PRConflictSegment{{Context: "a\r\n"}, hunk("o\r\n", "b\r\n", "t\r\n"), {Context: "z\r\n"}},
			"a\r\n<<<<<<< head\r\no\r\n||||||| ancestor\r\nb\r\n=======\r\nt\r\n>>>>>>> base\r\nz\r\n",
		},
		{
			"crlf on the first line, no final newline",
			[]forges.PRConflictSegment{hunk("o\r\no2", "b\r\nb2", "t\r\nt2")},
			"<<<<<<< head\r\no\r\no2\r\n||||||| ancestor\r\nb\r\nb2\r\n=======\r\nt\r\nt2\r\n>>>>>>> base\r\n",
		},
		{
			"one side converted to lf",
			[]forges.PRConflictSegment{hunk("o\n", "b\r\n", "t\r\n")},
			"<<<<<<< head\no\n||||||| ancestor\nb\r\n=======\nt\r\n>>>>>>> base\n",
		},
		{
			"lf before the conflict",
			[]forges.PRConflictSegment{{Context: "a\r\nb\n"}, hunk("o\r\n", "b\r\n", "t\r\n")},
			"a\r\nb\n<<<<<<< head\no\r\n||||||| ancestor\nb\r\n=======\nt\r\n>>>>>>> base\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := renderConflictFile(forges.PRConflictFile{Segments: tt.segments}); got != tt.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
		})
	}
}

func TestPRResolve(t *testing.T) {
	local := filepath.Join(t.TempDir(), "resolved")
	if err := os.WriteFile(local, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileArgs := []string{"4", "--file", "a.txt=" + local, "--base-sha", "base1"}

	tests := []struct {
		name  string
		args  []string
		files map[string]string
		err   string
	}{
		{"ours", []string{"4", "--ours"}, map[string]string{"a.txt": "top\nours\n", "b.txt": "bo\n"}, ""},
		{"theirs", []string{"4", "--theirs"}, map[string]string{"a.txt": "top\ntheirs", "b.txt": "bt\n"}, ""},
		{"file and side", append(fileArgs, "--head-sha", "head1", "--theirs"), map[string]string{"a.txt": "mine\n", "b.txt": "bt\n"}, ""},
		{"nothing given", []string{"4"}, nil, "--ours, --theirs or --file is required"},
		{"file without SHAs", []string{"4", "--file", "a.txt=" + local}, nil, "--file requires --head-sha and --base-sha"},
		{"branch moved", append(fileArgs, "--head-sha", "head0", "--ours"), nil, "the head branch has moved to head1"},
		{"base moved", []string{"4", "--file", "a.txt=" + local, "--ours", "--head-sha", "head1", "--base-sha", "base0"}, nil, "the base branch has moved to base1"},
		{"file left over", append(fileArgs, "--head-sha", "head1"), nil, "b.txt has no resolution"},
		{"unknown file", []string{"4", "--ours", "--file", "c.txt=" + local, "--head-sha", "head1", "--base-sha", "base1"}, nil, "c.txt has no conflict"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &arbinelMock{conflicts: testConflicts()}
			_, err := runWith(t, m, prResolveCmd(), tt.args...)
			if tt.err != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.err) {
					t.Errorf("err = %v, want %q", err, tt.err)
				}
				if m.resolved != nil {
					t.Error("a resolution was sent")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(m.resolved.Files, tt.files) {
				t.Errorf("files = %q, want %q", m.resolved.Files, tt.files)
			}
			if m.resolved.HeadSHA != "head1" || m.resolved.BaseSHA != "base1" {
				t.Errorf("SHAs = %s, %s", m.resolved.HeadSHA, m.resolved.BaseSHA)
			}
		})
	}
}

func TestPRResolveLocalOnly(t *testing.T) {
	conflicts := testConflicts()
	conflicts.Resolvable = false
	conflicts.Files[1].LocalReason = "binary"
	m := &arbinelMock{conflicts: conflicts}
	_, err := runWith(t, m, prResolveCmd(), "4", "--ours")
	if err == nil || err.Error() != "b.txt has to be resolved in a checkout: binary" {
		t.Errorf("err = %v", err)
	}
	if m.resolved != nil {
		t.Error("a resolution was sent")
	}
}

func TestPRConflictFileLocalOnly(t *testing.T) {
	conflicts := testConflicts()
	conflicts.Files[1].Path = "b\x1b]0;x\x07.txt"
	conflicts.Files[1].LocalReason = "binary"
	_, err := runWith(t, &arbinelMock{conflicts: conflicts}, prConflictsCmd(), "4", conflicts.Files[1].Path)
	if err == nil || err.Error() != "b]0;x.txt has to be resolved in a checkout: binary" {
		t.Errorf("err = %q", err)
	}
}

// A conflicted file without segments would be emptied by picking a side.
func TestPRResolveNoSegments(t *testing.T) {
	local := filepath.Join(t.TempDir(), "resolved")
	if err := os.WriteFile(local, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflicts := testConflicts()
	conflicts.Files[1].Segments = nil
	m := &arbinelMock{conflicts: conflicts}
	_, err := runWith(t, m, prResolveCmd(), "4", "--theirs")
	if err == nil || err.Error() != "the server sent no content for b.txt: add --file b.txt=LOCAL_FILE" {
		t.Errorf("err = %v", err)
	}
	if m.resolved != nil {
		t.Error("a resolution was sent")
	}

	m = &arbinelMock{conflicts: testConflicts()}
	m.conflicts.Files[1].Segments = nil
	if _, err := runWith(t, m, prResolveCmd(), "4", "--theirs", "--file", "b.txt="+local, "--head-sha", "head1", "--base-sha", "base1"); err != nil {
		t.Fatal(err)
	}
	if got := m.resolved.Files["b.txt"]; got != "mine\n" {
		t.Errorf("b.txt = %q", got)
	}
}

func TestPRConflictsSanitizesServerValues(t *testing.T) {
	conflicts := testConflicts()
	conflicts.HeadSHA = "head\x1b]0;x\x07"
	conflicts.Files[1].Kind = "both\x1b[2Jmodified"
	conflicts.Files[1].LocalReason = "bin\x1bary"
	old := flagOutput
	flagOutput = "plain"
	t.Cleanup(func() { flagOutput = old })
	out, err := runWith(t, &arbinelMock{conflicts: conflicts}, prConflictsCmd(), "4")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out, '\x1b') {
		t.Errorf("plain output has an escape: %q", out)
	}
	_, err = runWith(t, &arbinelMock{conflicts: conflicts}, prResolveCmd(), "4", "--ours", "--head-sha", "head0", "--base-sha", "base1")
	if err == nil || strings.ContainsRune(err.Error(), '\x1b') {
		t.Errorf("err = %q", err)
	}
}

func TestPRResolveSigningUnavailable(t *testing.T) {
	conflicts := testConflicts()
	conflicts.Resolvable = false
	conflicts.SigningUnavailable = true
	m := &arbinelMock{conflicts: conflicts}
	_, err := runWith(t, m, prResolveCmd(), "4", "--ours")
	if err == nil || !strings.Contains(err.Error(), "requires signed commits") {
		t.Errorf("err = %v", err)
	}
	if m.resolved != nil {
		t.Error("a resolution was sent")
	}
}

func TestIssueMove(t *testing.T) {
	out, err := runWith(t, &arbinelMock{}, issueMoveCmd(), "4", "new/place")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Moved #4 to new/place#5\nhttps://x.test/i\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	for _, target := range []string{"place", "/place", "new/", "a/b/c"} {
		if _, err := runWith(t, &arbinelMock{}, issueMoveCmd(), "4", target); err == nil {
			t.Errorf("target %q: expected an error", target)
		}
	}
}

func TestPages(t *testing.T) {
	out, err := runWith(t, &arbinelMock{}, pagesStatusCmd())
	if err != nil {
		t.Fatal(err)
	}
	if want := "Build:       succeeded\nDeploy key:  missing\n"; out != want {
		t.Errorf("got %q, want %q", out, want)
	}
	if out, err = runWith(t, &arbinelMock{}, pagesLogCmd()); err != nil || out != "built\n" {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestPackageVulnerabilities(t *testing.T) {
	m := &arbinelMock{scans: []forges.PackageScan{{
		Platform: "linux/amd64", Status: "done",
		Vulnerabilities: []forges.PackageVulnerability{{ID: "CVE-1", Severity: "High", Package: "ssl", Version: "1", FixVersion: "2"}},
	}}}
	out, err := runWith(t, m, packageVulnerabilitiesCmd(), "team/app/worker", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "CVE-1") {
		t.Errorf("output = %q", out)
	}
	if want := []string{"team", "container", "app/worker", "1.0"}; !reflect.DeepEqual(m.scanned, want) {
		t.Errorf("scanned %v, want %v", m.scanned, want)
	}
}

func TestPackageVulnerabilitiesUnfinishedScan(t *testing.T) {
	m := &arbinelMock{scans: []forges.PackageScan{
		{Platform: "linux/arm64", Status: "failed", Error: "no\x1b space"},
		{Platform: "linux/amd64", Status: "done", Vulnerabilities: []forges.PackageVulnerability{{ID: "CVE\x1b-1"}}},
	}}
	for format, wantOut := range map[string]string{"table": "CVE-1", "json": `"status": "failed"`} {
		t.Run(format, func(t *testing.T) {
			oldOutput, stderr := flagOutput, os.Stderr
			t.Cleanup(func() { flagOutput, os.Stderr = oldOutput, stderr })
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			flagOutput, os.Stderr = format, w
			out, err := runWith(t, m, packageVulnerabilitiesCmd(), "team/app", "1.0")
			_ = w.Close()
			if err != nil {
				t.Fatal(err)
			}
			warning, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if want := "forge: the scan of linux/arm64 is not complete: failed: no space\n"; string(warning) != want {
				t.Errorf("stderr = %q, want %q", warning, want)
			}
			if !strings.Contains(out, wantOut) {
				t.Errorf("output = %q, want it to contain %q", out, wantOut)
			}
		})
	}
}

// The server answers 404 for a missing image and for one it does not scan.
func TestPackageVulnerabilitiesNotFound(t *testing.T) {
	_, err := runWith(t, &arbinelMock{scanErr: forges.ErrNotFound}, packageVulnerabilitiesCmd(), "team/app", "1.0")
	if !errors.Is(err, forges.ErrNotFound) || !strings.Contains(err.Error(), "does not scan it") {
		t.Errorf("err = %v", err)
	}
}

func TestCommitChangeID(t *testing.T) {
	out, err := runWith(t, &arbinelMock{changeID: "kxyz"}, commitChangeIDCmd(), "main")
	if err != nil || out != "kxyz\n" {
		t.Errorf("got %q, %v", out, err)
	}
	if _, err := runWith(t, &arbinelMock{}, commitChangeIDCmd(), "main"); err == nil || err.Error() != "commit main has no change ID" {
		t.Errorf("err = %v", err)
	}
}

func TestArbinelCommandsNotSupported(t *testing.T) {
	tests := map[string]struct {
		cmd  *cobra.Command
		args []string
	}{
		"issue move":              {issueMoveCmd(), []string{"1", "a/b"}},
		"pr conflicts":            {prConflictsCmd(), []string{"1"}},
		"pr resolve":              {prResolveCmd(), []string{"1", "--ours"}},
		"pages status":            {pagesStatusCmd(), nil},
		"pages log":               {pagesLogCmd(), nil},
		"package vulnerabilities": {packageVulnerabilitiesCmd(), []string{"a/b", "1"}},
		"commit change-id":        {commitChangeIDCmd(), []string{"main"}},
	}
	for name, tt := range tests {
		_, err := runWith(t, &mockForge{}, tt.cmd, append([]string{}, tt.args...)...)
		if err == nil || !strings.Contains(err.Error(), "not supported by this forge") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestPRConflictFileExport(t *testing.T) {
	conflicts := testConflicts()
	conflicts.Files[0].MarkerSize = maxMarkerSize + 1
	conflicts.Files[1].Segments = nil
	m := &arbinelMock{conflicts: conflicts}
	if _, err := runWith(t, m, prConflictsCmd(), "4", "a.txt"); err == nil || !strings.Contains(err.Error(), "conflict markers in a.txt") {
		t.Errorf("large markers: err = %v", err)
	}
	if _, err := runWith(t, m, prConflictsCmd(), "4", "b.txt"); err == nil || err.Error() != "the server sent no content for b.txt" {
		t.Errorf("no segments: err = %v", err)
	}

	old := flagOutput
	flagOutput = "json"
	t.Cleanup(func() { flagOutput = old })
	out, err := runWith(t, &arbinelMock{conflicts: testConflicts()}, prConflictsCmd(), "4", "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"head_sha": "head1"`, `"base_sha": "base1"`, `"path": "a.txt"`} {
		if !strings.Contains(out, want) {
			t.Errorf("JSON misses %s:\n%s", want, out)
		}
	}
}

func TestPRResolveFileWithEquals(t *testing.T) {
	local := filepath.Join(t.TempDir(), "x=y")
	if err := os.WriteFile(local, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflicts := testConflicts()
	conflicts.Files[0].Path = "a=b.txt"
	m := &arbinelMock{conflicts: conflicts}
	args := []string{"4", "--ours", "--file", "a=b.txt=" + local, "--head-sha", "head1", "--base-sha", "base1"}
	if _, err := runWith(t, m, prResolveCmd(), args...); err != nil {
		t.Fatal(err)
	}
	if got := m.resolved.Files["a=b.txt"]; got != "mine\n" {
		t.Errorf("a=b.txt = %q", got)
	}

	conflicts = testConflicts()
	conflicts.Files[0].Path, conflicts.Files[1].Path = "a", "a=b"
	args = []string{"4", "--file", "a=b=" + local, "--head-sha", "head1", "--base-sha", "base1"}
	if _, err := runWith(t, &arbinelMock{conflicts: conflicts}, prResolveCmd(), args...); err == nil || !strings.Contains(err.Error(), "more than one conflicted file") {
		t.Errorf("ambiguous: err = %v", err)
	}
}
