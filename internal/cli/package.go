package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/git-pkgs/forge"
	"github.com/git-pkgs/forge/internal/output"
	"github.com/git-pkgs/forge/internal/resolve"
	"github.com/spf13/cobra"
)

var packageCmd = &cobra.Command{
	Use:   "package",
	Short: "View published packages (Arbinel only)",
}

func init() {
	rootCmd.AddCommand(packageCmd)
	packageCmd.AddCommand(packageVulnerabilitiesCmd())
}

func packageVulnerabilitiesCmd() *cobra.Command {
	var flagType string

	cmd := &cobra.Command{
		Use:     "vulnerabilities <owner/name> <version>",
		Aliases: []string{"vulns"},
		Short:   "List known vulnerabilities in a package version",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Container image names may hold further slashes.
			owner, name, ok := strings.Cut(args[0], "/")
			if !ok || owner == "" || name == "" {
				return fmt.Errorf("invalid package %q, expected OWNER/NAME", args[0])
			}

			forge, err := resolve.ForgeForDomain(domainFromFlags())
			if err != nil {
				return err
			}
			scanner, ok := forge.(forges.PackageScanProvider)
			if !ok {
				return notSupported(forges.ErrNotSupported, "package vulnerabilities")
			}
			scans, err := scanner.ListPackageScans(cmd.Context(), owner, flagType, name, args[1])
			if errors.Is(err, forges.ErrNotFound) {
				return fmt.Errorf("no scan of %s %s: the image does not exist or the server does not scan it: %w", args[0], args[1], err)
			}
			if err != nil {
				return fmt.Errorf("listing vulnerabilities of %s %s: %w", args[0], args[1], err)
			}

			warnUnfinishedScans(scans)

			p := printer()
			if p.Format == output.JSON {
				return p.PrintJSON(scans)
			}

			rows := vulnerabilityRows(scans)
			if p.Format == output.Plain {
				lines := make([]string, len(rows))
				for i, r := range rows {
					lines[i] = strings.Join(r, "\t")
				}
				p.PrintPlain(lines)
				return nil
			}
			p.PrintTable([]string{"PLATFORM", "SEVERITY", "ID", "PACKAGE", "VERSION", "FIXED IN"}, rows)
			return nil
		},
	}

	cmd.Flags().StringVar(&flagType, "type", "container", "Package type")
	return cmd
}

// warnUnfinishedScans keeps an empty list from reading as a clean result when
// an image has no current report.
func warnUnfinishedScans(scans []forges.PackageScan) {
	for _, s := range scans {
		if s.Status == "done" {
			continue
		}
		image := s.Platform
		if image == "" {
			image = s.Digest
		}
		msg := fmt.Sprintf("forge: the scan of %s is not complete: %s", image, s.Status)
		if s.Error != "" {
			msg += ": " + s.Error
		}
		_, _ = fmt.Fprintln(os.Stderr, output.Sanitize(msg))
	}
}

func vulnerabilityRows(scans []forges.PackageScan) [][]string {
	var rows [][]string
	for _, s := range scans {
		for _, v := range s.Vulnerabilities {
			row := []string{s.Platform, v.Severity, v.ID, v.Package, v.Version, v.FixVersion}
			for i := range row {
				row[i] = output.Sanitize(row[i])
			}
			rows = append(rows, row)
		}
	}
	return rows
}
