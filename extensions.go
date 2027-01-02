package forges

import (
	"context"
	"time"
)

// The interfaces in this file are implemented by forge backends that offer
// the operation. Like APIBaseURLProvider they are optional: assert a Forge to
// one of them to find out whether its forge has the feature.

// IssueMover moves issues between repositories.
type IssueMover interface {
	MoveIssue(ctx context.Context, owner, repo string, number int, targetOwner, targetRepo string) (*MovedIssue, error)
}

// MovedIssue is where an issue ended up.
type MovedIssue struct {
	Owner   string `json:"owner"`
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
}

// PRConflictResolver lists the merge conflicts of a pull request and resolves
// them without a checkout.
type PRConflictResolver interface {
	GetPRConflicts(ctx context.Context, owner, repo string, number int) (*PRConflicts, error)
	// ResolvePRConflicts merges the base branch into the head branch with the
	// given file contents and returns the SHA of the merge commit.
	ResolvePRConflicts(ctx context.Context, owner, repo string, number int, opts ResolvePRConflictsOpts) (string, error)
}

// PRConflicts holds the conflicts of merging a pull request's base branch into
// its head branch.
type PRConflicts struct {
	HeadSHA string `json:"head_sha"`
	BaseSHA string `json:"base_sha"`
	// Resolvable is false if any file has a LocalReason or SigningUnavailable
	// is set.
	Resolvable bool `json:"resolvable"`
	// SigningUnavailable reports that the head branch requires signed commits
	// and the forge won't sign the merge commit.
	SigningUnavailable bool             `json:"signing_unavailable"`
	Files              []PRConflictFile `json:"files"`
}

// PRConflictFile is one conflicted file of a pull request.
type PRConflictFile struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // text, add-add, binary, modify-delete, rename, etc.
	// LocalReason says why the file has to be resolved in a checkout. It is
	// empty when the forge can resolve it.
	LocalReason string   `json:"local_reason,omitempty"`
	Messages    []string `json:"messages,omitempty"`
	// MarkerSize is the length of the file's conflict markers.
	MarkerSize int `json:"marker_size,omitempty"`
	// Segments hold the file in order.
	Segments []PRConflictSegment `json:"segments,omitempty"`
}

// PRConflictSegment holds either lines that merged cleanly or one conflict.
type PRConflictSegment struct {
	Context  string          `json:"context,omitempty"`
	Conflict *PRConflictHunk `json:"conflict,omitempty"`
}

// PRConflictHunk holds the lines of one conflict on each side.
type PRConflictHunk struct {
	Ours   string `json:"ours"`   // head branch
	Base   string `json:"base"`   // merge base
	Theirs string `json:"theirs"` // base branch
}

// ResolvePRConflictsOpts holds options for resolving a pull request's
// conflicts.
type ResolvePRConflictsOpts struct {
	// HeadSHA and BaseSHA are those of the PRConflicts being resolved. The
	// forge refuses the resolution if either branch has moved since.
	HeadSHA string
	BaseSHA string
	Message string // empty for the forge's default
	// Files maps the path of every conflicted file to its resolved content.
	Files map[string]string
}

// PagesProvider reports on the static site published from a repository.
type PagesProvider interface {
	GetPagesStatus(ctx context.Context, owner, repo string) (*PagesStatus, error)
	// GetPagesLog returns the latest build log as plain text.
	GetPagesLog(ctx context.Context, owner, repo string) (string, error)
}

// PagesStatus is the state of a repository's Pages site.
type PagesStatus struct {
	Build             string `json:"build"` // succeeded, failed, in_progress, not_built or unknown
	SiteID            string `json:"site_id"`
	DeployKeyRequired bool   `json:"deploy_key_required"`
	DeployKeyPresent  bool   `json:"deploy_key_present"` // only meaningful if DeployKeyRequired is set
}

// PackageScanProvider reports known vulnerabilities in published packages.
type PackageScanProvider interface {
	// ListPackageScans returns one scan per image of a package version, so a
	// multi-platform container version has one for each platform.
	ListPackageScans(ctx context.Context, owner, packageType, name, version string) ([]PackageScan, error)
}

// PackageScan is the vulnerability scan of one image of a package version.
type PackageScan struct {
	Platform string `json:"platform,omitempty"`
	Digest   string `json:"digest"`
	// Status is not_scanned, queued, running, done or failed. A scan that is
	// not done may still carry the previous report.
	Status          string                 `json:"status"`
	Scanner         string                 `json:"scanner,omitempty"`
	ScannedAt       *time.Time             `json:"scanned_at,omitempty"`
	Error           string                 `json:"error,omitempty"`
	Summary         *PackageScanSummary    `json:"summary,omitempty"` // nil if there is no report
	Vulnerabilities []PackageVulnerability `json:"vulnerabilities"`
}

// PackageScanSummary counts vulnerabilities by severity. Negligible ones are
// counted as low.
type PackageScanSummary struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
}

// PackageVulnerability is a vulnerability found in a package.
type PackageVulnerability struct {
	ID          string   `json:"id"`
	Package     string   `json:"package"`
	Version     string   `json:"version"`
	FixVersion  string   `json:"fix_version,omitempty"` // empty if there is no fix yet
	Severity    string   `json:"severity"`
	CVSSScore   float64  `json:"cvss_score,omitempty"`
	Description string   `json:"description,omitempty"`
	Links       []string `json:"links,omitempty"`
}

// ChangeIDProvider looks up the Jujutsu (jj) change IDs of commits.
type ChangeIDProvider interface {
	// GetChangeID returns the change ID of the commit ref points to, or an
	// empty string if the commit has none.
	GetChangeID(ctx context.Context, owner, repo, ref string) (string, error)
}

// MirrorDirection says which side of a mirror does the syncing.
type MirrorDirection string

const (
	// MirrorPush has the source repository's forge push to the destination.
	MirrorPush MirrorDirection = "push"
	// MirrorPull has the destination repository's forge fetch from the source.
	MirrorPull MirrorDirection = "pull"
)

// RepoMirrorer sets up recurring mirroring that the forge runs itself.
type RepoMirrorer interface {
	// MirrorDirections returns the directions CreateMirror can set up on an
	// existing repository.
	MirrorDirections() []MirrorDirection
	// CreateMirror enables mirroring between a repository and the one at
	// opts.URL. It returns ErrNotSupported without sending a request if the
	// direction isn't one of MirrorDirections.
	CreateMirror(ctx context.Context, owner, repo string, opts CreateMirrorOpts) error
}

// CreateMirrorOpts holds options for mirroring a repository.
type CreateMirrorOpts struct {
	Direction MirrorDirection
	// URL is the HTTP(S) clone URL of the other repository, without
	// credentials: the destination of a push or the source of a pull.
	URL string
	// Username and Password are what the forge authenticates to URL with. The
	// forge stores them. Both are empty to pull from a public repository.
	Username string
	Password string
}
