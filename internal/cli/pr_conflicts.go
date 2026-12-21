package cli

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

const defaultMarkerSize = 7

// maxMarkerSize bounds the marker length a server may ask for. Git's own
// conflict-marker-size attribute is rarely more than a few dozen.
const maxMarkerSize = 1024

// prConflictResolver resolves the PR number and repository a conflict command
// acts on.
func prConflictResolver(arg string) (r forges.PRConflictResolver, owner, repo string, number int, err error) {
	number, err = strconv.Atoi(arg)
	if err != nil {
		return nil, "", "", 0, fmt.Errorf("invalid PR number: %s", arg)
	}
	forge, owner, repo, _, err := resolve.Repo(flagRepo, flagForgeType)
	if err != nil {
		return nil, "", "", 0, err
	}
	r, ok := forge.(forges.PRConflictResolver)
	if !ok {
		return nil, "", "", 0, notSupported(forges.ErrNotSupported, "resolving pull request conflicts")
	}
	return r, owner, repo, number, nil
}

func prConflictsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "conflicts <number> [<path>]",
		Short: "List the merge conflicts of a pull request (Arbinel only)",
		Long: `List the files of a pull request that conflict with its base branch.

With a path, print that file with conflict markers instead, ready to edit and
pass to "forge pr resolve --file".`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, owner, repoName, number, err := prConflictResolver(args[0])
			if err != nil {
				return err
			}
			conflicts, err := r.GetPRConflicts(cmd.Context(), owner, repoName, number)
			if err != nil {
				return fmt.Errorf("getting conflicts of PR #%d: %w", number, err)
			}

			p := printer()
			if len(args) > 1 {
				f, err := findConflictFile(conflicts, args[1])
				if err != nil {
					return err
				}
				// The SHAs go with the file, since a later listing may
				// describe newer branches than the file was written against.
				if p.Format == output.JSON {
					return p.PrintJSON(struct {
						HeadSHA string                 `json:"head_sha"`
						BaseSHA string                 `json:"base_sha"`
						File    *forges.PRConflictFile `json:"file"`
					}{conflicts.HeadSHA, conflicts.BaseSHA, f})
				}
				if f.LocalReason != "" {
					return localOnlyError(*f)
				}
				if len(f.Segments) == 0 {
					return fmt.Errorf("the server sent no content for %s", output.Sanitize(f.Path))
				}
				if f.MarkerSize > maxMarkerSize {
					return fmt.Errorf("the server asked for %d-character conflict markers in %s, more than %d", f.MarkerSize, output.Sanitize(f.Path), maxMarkerSize)
				}
				if _, err := io.WriteString(os.Stdout, renderConflictFile(*f)); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(os.Stderr, "forge: resolve with --head-sha %s --base-sha %s\n",
					output.Sanitize(conflicts.HeadSHA), output.Sanitize(conflicts.BaseSHA))
				return nil
			}

			switch p.Format {
			case output.JSON:
				return p.PrintJSON(conflicts)
			case output.Plain:
				lines := make([]string, len(conflicts.Files))
				for i, f := range conflicts.Files {
					lines[i] = fmt.Sprintf("%s\t%s\t%s", output.Sanitize(f.Path), output.Sanitize(f.Kind), output.Sanitize(f.LocalReason))
				}
				p.PrintPlain(lines)
				return nil
			}

			_, _ = fmt.Fprintf(os.Stdout, "Head:  %s\n", output.Sanitize(conflicts.HeadSHA))
			_, _ = fmt.Fprintf(os.Stdout, "Base:  %s\n\n", output.Sanitize(conflicts.BaseSHA))
			rows := make([][]string, len(conflicts.Files))
			for i, f := range conflicts.Files {
				resolvable := "yes"
				if f.LocalReason != "" {
					resolvable = "no (" + output.Sanitize(f.LocalReason) + ")"
				}
				rows[i] = []string{output.Sanitize(f.Path), output.Sanitize(f.Kind), resolvable}
			}
			p.PrintTable([]string{"PATH", "KIND", "RESOLVABLE"}, rows)
			if conflicts.SigningUnavailable {
				_, _ = fmt.Fprintln(os.Stdout, "\nThe branch requires signed commits, so resolve the conflicts in a checkout.")
			}
			return nil
		},
	}
}

func findConflictFile(conflicts *forges.PRConflicts, path string) (*forges.PRConflictFile, error) {
	for i := range conflicts.Files {
		if conflicts.Files[i].Path == path {
			return &conflicts.Files[i], nil
		}
	}
	return nil, fmt.Errorf("%s has no conflict", path)
}

func localOnlyError(f forges.PRConflictFile) error {
	return fmt.Errorf("%s has to be resolved in a checkout: %s", output.Sanitize(f.Path), output.Sanitize(f.LocalReason))
}

// renderConflictFile writes the file the way git does with
// merge.conflictStyle=diff3.
func renderConflictFile(f forges.PRConflictFile) string {
	size := f.MarkerSize
	if size <= 0 {
		size = defaultMarkerSize
	}
	ours, theirs, base := pickSide(f, sideOurs), pickSide(f, sideTheirs), baseSide(f)
	var oursPos, theirsPos int
	var b strings.Builder
	eol := "\n"
	side := func(marker, label, lines string) {
		b.WriteString(strings.Repeat(marker, size) + label + eol + lines)
		if lines != "" && !strings.HasSuffix(lines, "\n") {
			b.WriteString(eol)
		}
	}
	for _, s := range f.Segments {
		if s.Conflict == nil {
			b.WriteString(s.Context)
			oursPos += len(s.Context)
			theirsPos += len(s.Context)
			continue
		}
		// Git's rule: the base's first line decides, unless either side
		// already uses LF at the conflict.
		eol = "\n"
		if lineEnding(ours, oursPos) != "\n" && lineEnding(theirs, theirsPos) != "\n" && lineEnding(base, 0) == "\r\n" {
			eol = "\r\n"
		}
		oursPos += len(s.Conflict.Ours)
		theirsPos += len(s.Conflict.Theirs)
		side("<", " head", s.Conflict.Ours)
		side("|", " ancestor", s.Conflict.Base)
		side("=", "", s.Conflict.Theirs)
		side(">", " base", "")
	}
	return b.String()
}

// lineEnding returns the ending of the last complete line before pos, or of
// the first line at the start of the file. It is empty if there is none.
func lineEnding(text string, pos int) string {
	i := strings.LastIndexByte(text[:pos], '\n')
	if pos == 0 {
		i = strings.IndexByte(text, '\n')
	}
	switch {
	case i < 0:
		return ""
	case i > 0 && text[i-1] == '\r':
		return "\r\n"
	default:
		return "\n"
	}
}

func baseSide(f forges.PRConflictFile) string {
	var b strings.Builder
	for _, s := range f.Segments {
		if s.Conflict == nil {
			b.WriteString(s.Context)
		} else {
			b.WriteString(s.Conflict.Base)
		}
	}
	return b.String()
}

type conflictSide int

const (
	sideNone conflictSide = iota
	sideOurs
	sideTheirs
)

func prResolveCmd() *cobra.Command {
	var (
		flagOurs    bool
		flagTheirs  bool
		flagFiles   []string
		flagMessage string
		flagHeadSHA string
		flagBaseSHA string
	)

	cmd := &cobra.Command{
		Use:   "resolve <number>",
		Short: "Resolve the merge conflicts of a pull request (Arbinel only)",
		Long: `Commit a merge of the base branch into the pull request's branch, with the
conflicts resolved as given.

Every conflicted file needs a resolution. --file sets the content of one file,
and --ours or --theirs picks a side for every conflict in the remaining files.
Files that merged cleanly are not affected.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			side := sideNone
			switch {
			case flagOurs:
				side = sideOurs
			case flagTheirs:
				side = sideTheirs
			}
			if side == sideNone && len(flagFiles) == 0 {
				return fmt.Errorf("--ours, --theirs or --file is required")
			}
			// The given content was written against one state of both
			// branches, and would undo whatever they gained since.
			if len(flagFiles) > 0 && (flagHeadSHA == "" || flagBaseSHA == "") {
				return fmt.Errorf("--file requires --head-sha and --base-sha, as printed by forge pr conflicts")
			}
			r, owner, repoName, number, err := prConflictResolver(args[0])
			if err != nil {
				return err
			}
			conflicts, err := r.GetPRConflicts(cmd.Context(), owner, repoName, number)
			if err != nil {
				return fmt.Errorf("getting conflicts of PR #%d: %w", number, err)
			}
			if flagHeadSHA != "" && !strings.EqualFold(flagHeadSHA, conflicts.HeadSHA) {
				return fmt.Errorf("the head branch has moved to %s: list the conflicts again", output.Sanitize(conflicts.HeadSHA))
			}
			if flagBaseSHA != "" && !strings.EqualFold(flagBaseSHA, conflicts.BaseSHA) {
				return fmt.Errorf("the base branch has moved to %s: list the conflicts again", output.Sanitize(conflicts.BaseSHA))
			}
			files, err := readResolvedFiles(flagFiles, conflicts)
			if err != nil {
				return err
			}
			resolved, err := resolveConflictFiles(conflicts, files, side)
			if err != nil {
				return err
			}

			sha, err := r.ResolvePRConflicts(cmd.Context(), owner, repoName, number, forges.ResolvePRConflictsOpts{
				HeadSHA: conflicts.HeadSHA,
				BaseSHA: conflicts.BaseSHA,
				Message: flagMessage,
				Files:   resolved,
			})
			if err != nil {
				return fmt.Errorf("resolving conflicts of PR #%d: %w", number, err)
			}

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(map[string]string{"sha": sha})
			}
			_, _ = fmt.Fprintf(os.Stdout, "Resolved the conflicts of #%d in %s\n", number, output.Sanitize(sha))
			return nil
		},
	}

	cmd.Flags().BoolVar(&flagOurs, "ours", false, "Use the pull request's side of each conflict")
	cmd.Flags().BoolVar(&flagTheirs, "theirs", false, "Use the base branch's side of each conflict")
	cmd.Flags().StringArrayVar(&flagFiles, "file", nil, "Use a local file as a file's resolved content (PATH=LOCAL_FILE, repeatable)")
	cmd.Flags().StringVarP(&flagMessage, "message", "m", "", "Message of the merge commit")
	cmd.Flags().StringVar(&flagHeadSHA, "head-sha", "", "Refuse unless the head branch is at this commit")
	cmd.Flags().StringVar(&flagBaseSHA, "base-sha", "", "Refuse unless the base branch is at this commit")
	cmd.MarkFlagsMutuallyExclusive("ours", "theirs")
	return cmd
}

func readResolvedFiles(flags []string, conflicts *forges.PRConflicts) (map[string]string, error) {
	files := make(map[string]string, len(flags))
	for _, f := range flags {
		path, local, ok, err := splitFileFlag(f, conflicts)
		if err != nil {
			return nil, err
		}
		if !ok || path == "" || local == "" {
			return nil, fmt.Errorf("invalid --file %q, expected PATH=LOCAL_FILE", f)
		}
		if _, ok := files[path]; ok {
			return nil, fmt.Errorf("--file was given twice for %s", path)
		}
		content, err := os.ReadFile(local)
		if err != nil {
			return nil, err
		}
		files[path] = string(content)
	}
	return files, nil
}

// splitFileFlag splits a --file value at the "=" that follows a conflicted
// path, so either side may contain "=" too. Without such a path it splits at
// the first "=".
func splitFileFlag(f string, conflicts *forges.PRConflicts) (path, local string, ok bool, err error) {
	conflicted := make(map[string]bool, len(conflicts.Files))
	for _, c := range conflicts.Files {
		conflicted[c.Path] = true
	}
	found := false
	for i := range len(f) {
		if f[i] != '=' || !conflicted[f[:i]] {
			continue
		}
		if found {
			return "", "", false, fmt.Errorf("--file %q matches more than one conflicted file", f)
		}
		path, local, found = f[:i], f[i+1:], true
	}
	if found {
		return path, local, true, nil
	}
	path, local, ok = strings.Cut(f, "=")
	return path, local, ok, nil
}

// resolveConflictFiles returns the resolved content of every conflicted file,
// taken from files or else by picking side.
func resolveConflictFiles(conflicts *forges.PRConflicts, files map[string]string, side conflictSide) (map[string]string, error) {
	if conflicts.SigningUnavailable {
		return nil, fmt.Errorf("the branch requires signed commits, so the conflicts have to be resolved in a checkout")
	}
	resolved := make(map[string]string, len(conflicts.Files))
	for _, f := range conflicts.Files {
		if f.LocalReason != "" {
			return nil, localOnlyError(f)
		}
		if content, ok := files[f.Path]; ok {
			resolved[f.Path] = content
			continue
		}
		// Picking a side of nothing would empty the file.
		if len(f.Segments) == 0 {
			return nil, fmt.Errorf("the server sent no content for %s: add --file %s=LOCAL_FILE", output.Sanitize(f.Path), output.Sanitize(f.Path))
		}
		if side == sideNone {
			return nil, fmt.Errorf("%s has no resolution: add --file %s=LOCAL_FILE, --ours or --theirs", output.Sanitize(f.Path), output.Sanitize(f.Path))
		}
		resolved[f.Path] = pickSide(f, side)
	}
	for path := range files {
		if _, ok := resolved[path]; !ok {
			return nil, fmt.Errorf("%s has no conflict", output.Sanitize(path))
		}
	}
	if !conflicts.Resolvable {
		return nil, fmt.Errorf("the conflicts have to be resolved in a checkout")
	}
	return resolved, nil
}

func pickSide(f forges.PRConflictFile, side conflictSide) string {
	var b strings.Builder
	for _, s := range f.Segments {
		switch {
		case s.Conflict == nil:
			b.WriteString(s.Context)
		case side == sideOurs:
			b.WriteString(s.Conflict.Ours)
		default:
			b.WriteString(s.Conflict.Theirs)
		}
	}
	return b.String()
}
