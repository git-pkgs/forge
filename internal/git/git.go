// Package git provides helpers for interacting with local git repositories and configurations.
package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge"
)

const (
	forgeMergeBaseKey = "forge-merge-base"
	forgePRKey        = "forge-pr"
	forgePRRepoKey    = "forge-pr-repo"
)

var prRefRE = regexp.MustCompile(`^refs/pull/(\d+)/head$`)

// GetOrFetchBaseBranch returns the base branch of the given branch.
// It first checks the local git configuration for a cached value.
// If not found, it queries the forge API for an open pull request for the branch,
// caches the base branch name in the local git configuration, and returns it.
// If branch is empty, it uses the current branch.
func GetOrFetchBaseBranch(ctx context.Context, f forges.Forge, dir, owner, repo, branch string, forceRefresh bool) (string, error) {
	if branch == "" {
		curr, err := CurrentBranch(ctx, dir)
		if err != nil {
			return "", err
		}
		branch = curr
	}
	if branch == "" {
		return "", fmt.Errorf("empty branch name")
	}

	// 1. Check local git config
	configKey := branchConfigKey(branch, forgeMergeBaseKey)
	if !forceRefresh {
		if cached, err := getLocalConfig(ctx, dir, configKey); err == nil && cached != "" {
			return cached, nil
		}
	}

	// 2. Fetch base branch via forge API
	prs, err := f.PullRequests().List(ctx, owner, repo, forges.ListPROpts{
		State: "open",
		Head:  branch,
	})
	if err != nil {
		return "", fmt.Errorf("failed to list pull requests: %w", err)
	}

	var baseBranch string
	for _, pr := range prs {
		// GitLab, Gitea, and Bitbucket do not support filtering by Head on the server side,
		// so we must filter client-side. We check if the head branch ref matches the requested branch.
		if pr.Head.Ref == branch {
			baseBranch = pr.Base.Ref
			break
		}
	}

	if baseBranch == "" {
		return "", fmt.Errorf("no open pull request found for branch %q", branch)
	}

	// 3. Cache the resolved base branch in local git config
	// Even if caching fails, we still return the resolved base branch.
	_ = SetBaseBranch(ctx, dir, branch, baseBranch)

	return baseBranch, nil
}

// SetBaseBranch caches the base branch for a branch in the local git configuration.
func SetBaseBranch(ctx context.Context, dir, branch, base string) error {
	if branch == "" {
		return fmt.Errorf("empty branch name")
	}
	if base == "" {
		return fmt.Errorf("empty base branch name")
	}
	configKey := branchConfigKey(branch, forgeMergeBaseKey)
	_, err := runGit(ctx, dir, "config", "--local", configKey, base)
	return err
}

// SetPRNumber caches the pull request number for a branch in the local git
// configuration, together with the repository it belongs to. repo identifies
// that repository as "domain/owner/repo" so a number cached for one forge is
// not reused for another.
func SetPRNumber(ctx context.Context, dir, branch string, number int, repo string) error {
	if branch == "" {
		return fmt.Errorf("empty branch name")
	}
	if number <= 0 {
		return fmt.Errorf("invalid pull request number %d", number)
	}
	if repo == "" {
		return fmt.Errorf("empty repository for pull request %d", number)
	}
	// Unset the old repository first so a failed write leaves an untrusted entry.
	repoKey := branchConfigKey(branch, forgePRRepoKey)
	if _, err := getLocalConfig(ctx, dir, repoKey); err == nil {
		if _, err := runGit(ctx, dir, "config", "--local", "--unset", repoKey); err != nil {
			return err
		}
	}
	if _, err := runGit(ctx, dir, "config", "--local", branchConfigKey(branch, forgePRKey), strconv.Itoa(number)); err != nil {
		return err
	}
	_, err := runGit(ctx, dir, "config", "--local", repoKey, repo)
	return err
}

// CachedPR is a pull request number cached for a branch.
type CachedPR struct {
	Number int
	// Repo is the "domain/owner/repo" the number was cached for. It is empty
	// for entries written before the repository was recorded, and for a number
	// read from a gh refs/pull ref.
	Repo string
	// Remote is the branch's configured remote. It is set only for a number
	// read from a gh refs/pull ref, which names no repository itself.
	Remote string
}

// GetCachedPR returns the cached pull request number for a branch, along with
// what it was cached for, so the caller can check it against its target.
func GetCachedPR(ctx context.Context, dir, branch string) (CachedPR, error) {
	if branch == "" {
		return CachedPR{}, fmt.Errorf("empty branch name")
	}
	if out, err := getLocalConfig(ctx, dir, branchConfigKey(branch, forgePRKey)); err == nil {
		n, err := strconv.Atoi(out)
		if err != nil {
			return CachedPR{}, err
		}
		repo, _ := getLocalConfig(ctx, dir, branchConfigKey(branch, forgePRRepoKey))
		return CachedPR{Number: n, Repo: repo}, nil
	}

	// Fall back to gh CLI's format (refs/pull/<n>/head in branch.<name>.merge).
	// The regex only matches refs/pull/<n>/head, so refs/heads/* values are
	// safely rejected.
	out, err := getLocalConfig(ctx, dir, branchConfigKey(branch, "merge"))
	if err != nil {
		return CachedPR{}, err
	}
	m := prRefRE.FindStringSubmatch(out)
	if m == nil {
		return CachedPR{}, fmt.Errorf("not a PR ref")
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return CachedPR{}, err
	}
	remote, _ := getLocalConfig(ctx, dir, branchConfigKey(branch, "remote"))
	return CachedPR{Number: n, Remote: remote}, nil
}

// CurrentBranch returns the current local branch name.
func CurrentBranch(ctx context.Context, dir string) (string, error) {
	branch, err := runGit(ctx, dir, "branch", "--show-current")
	if err != nil {
		return "", fmt.Errorf("failed to get current branch: %w", err)
	}
	return branch, nil
}

// Commit holds the message of a single commit.
type Commit struct {
	Subject string
	Body    string
}

// CommitsBetween returns the non-merge commits reachable from headRef but not
// from baseRef, oldest first.
func CommitsBetween(ctx context.Context, dir, baseRef, headRef string) ([]Commit, error) {
	out, err := runGit(ctx, dir, "-c", "log.showSignature=false", "log", "--no-merges", "--reverse",
		"--format=%s%x00%b%x00", baseRef+".."+headRef)
	if err != nil {
		return nil, err
	}
	fields := strings.Split(out, "\x00")
	commits := make([]Commit, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		commits = append(commits, Commit{
			Subject: strings.TrimSpace(fields[i]),
			Body:    strings.TrimSpace(fields[i+1]),
		})
	}
	return commits, nil
}

// RefExists reports whether the fully qualified ref exists.
func RefExists(ctx context.Context, dir, ref string) bool {
	_, err := runGit(ctx, dir, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

// AddRemote adds a remote called name that points at url.
func AddRemote(ctx context.Context, dir, name, url string) error {
	_, err := runGit(ctx, dir, "remote", "add", "--", name, url)
	return err
}

// CheckRemoteName reports whether name can be used as a remote name. Git names
// remote-tracking refs refs/remotes/<name>/..., so the same ref-name rules apply.
func CheckRemoteName(ctx context.Context, name string) error {
	if _, err := runGit(ctx, "", "check-ref-format", "refs/remotes/"+name+"/x"); err != nil {
		return fmt.Errorf("%q is not a valid remote name", name)
	}
	return nil
}

// defaultRemoteKey is the local git config key holding the checkout's default remote.
const defaultRemoteKey = "forge.remote"

// DefaultRemote returns the default remote chosen for this checkout with
// SetDefaultRemote. Only the repository's own git config counts, so a global
// setting does not leak in. It returns "" when none was chosen.
func DefaultRemote(ctx context.Context, dir string) string {
	out, err := getLocalConfig(ctx, dir, defaultRemoteKey)
	if err != nil {
		return ""
	}
	return out
}

// SetDefaultRemote saves name as the default remote for this checkout in the
// repository's local git config.
func SetDefaultRemote(ctx context.Context, dir, name string) error {
	if name == "" {
		return fmt.Errorf("empty remote name")
	}
	_, err := runGit(ctx, dir, "config", "--local", "--replace-all", defaultRemoteKey, name)
	return err
}

// configKeyNotSet is the exit status git config uses when the key is not set.
const configKeyNotSet = 5

// UnsetDefaultRemote removes the checkout's default remote. It is not an error
// when none was set, but a failure such as running outside a repository is.
func UnsetDefaultRemote(ctx context.Context, dir string) error {
	_, err := runGit(ctx, dir, "config", "--local", "--unset-all", defaultRemoteKey)
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == configKeyNotSet {
		return nil
	}
	return err
}

// Remotes returns the names of the configured remotes.
func Remotes(ctx context.Context, dir string) ([]string, error) {
	out, err := runGit(ctx, dir, "remote")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(out, "\n"), nil
}

// RefOID returns the object ID of an exact ref, or an empty string if absent.
func RefOID(ctx context.Context, dir, ref string) (string, error) {
	oid, err := runGit(ctx, dir, "show-ref", "--verify", "--hash", "--", ref)
	if err != nil {
		// Only --quiet distinguishes a missing ref (exit 1) from bad objects.
		_, checkErr := runGit(ctx, dir, "show-ref", "--verify", "--quiet", "--", ref)
		var exit *exec.ExitError
		if errors.As(checkErr, &exit) && exit.ExitCode() == 1 {
			return "", nil
		}
	}
	return oid, err
}

// AheadBehind counts commits unique to the local and remote tips, respectively.
func AheadBehind(ctx context.Context, dir, local, remote string) (int, int, error) {
	out, err := runGit(ctx, dir, "rev-list", "--left-right", "--count", local+"..."+remote, "--")
	if err != nil {
		return 0, 0, err
	}
	var ahead, behind int
	if _, err := fmt.Sscan(out, &ahead, &behind); err != nil {
		return 0, 0, fmt.Errorf("parse git rev-list counts: %w", err)
	}
	return ahead, behind, nil
}

// PushBranch pushes a local branch to the same branch name on a remote. It
// configures upstream tracking only when the remote fetches from and pushes to
// the same repository, so a fork push URL cannot replace existing tracking for
// the upstream repository.
func PushBranch(ctx context.Context, dir, remote, branch string) error {
	if remote == "" {
		return fmt.Errorf("empty remote name")
	}
	if branch == "" {
		return fmt.Errorf("empty branch name")
	}

	ref := "refs/heads/" + branch
	args := []string{"push"}
	if remoteFetchAndPushReposMatch(ctx, dir, remote) {
		args = append(args, "--set-upstream")
	}
	args = append(args, remote, ref+":"+ref)
	if _, err := runGit(ctx, dir, args...); err != nil {
		return fmt.Errorf("failed to push branch %q to remote %q: %w", branch, remote, err)
	}
	return nil
}

func remoteFetchAndPushReposMatch(ctx context.Context, dir, remote string) bool {
	fetchURL, err := runGit(ctx, dir, "remote", "get-url", remote)
	if err != nil {
		return false
	}
	pushURL, err := runGit(ctx, dir, "remote", "get-url", "--push", remote)
	if err != nil {
		return false
	}
	if fetchURL == pushURL {
		return true
	}

	fetchDomain, fetchOwner, fetchRepo, fetchErr := forges.ParseRepoURL(fetchURL)
	pushDomain, pushOwner, pushRepo, pushErr := forges.ParseRepoURL(pushURL)
	return fetchErr == nil && pushErr == nil &&
		strings.EqualFold(fetchDomain, pushDomain) &&
		strings.EqualFold(fetchOwner, pushOwner) &&
		strings.EqualFold(fetchRepo, pushRepo)
}

func branchConfigKey(branch, name string) string {
	return fmt.Sprintf("branch.%s.%s", branch, name)
}

func getLocalConfig(ctx context.Context, dir, key string) (string, error) {
	return runGit(ctx, dir, "config", "--local", "--get", key)
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if stderr.Len() > 0 {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}
