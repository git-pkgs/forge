package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const sectionDefault = "default"

func TestParseINI(t *testing.T) {
	input := `
# This is a comment
; This is also a comment

[default]
output = json
forge-type = gitlab
remote = devrepo

[github.com]
token = ghp_abc123

[gitea.example.com]
type = gitea
token = abc123
`

	sections, err := parseINI(strings.NewReader(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if sections[sectionDefault]["output"] != "json" {
		t.Errorf("expected output=json, got %q", sections[sectionDefault]["output"])
	}
	if sections[sectionDefault]["forge-type"] != "gitlab" {
		t.Errorf("expected forge-type=gitlab, got %q", sections[sectionDefault]["forge-type"])
	}
	if sections[sectionDefault]["remote"] != "devrepo" {
		t.Errorf("expected remote=devrepo, got %q", sections[sectionDefault]["remote"])
	}
	if sections["github.com"]["token"] != "ghp_abc123" {
		t.Errorf("expected github.com token=ghp_abc123, got %q", sections["github.com"]["token"])
	}
	if sections["gitea.example.com"]["type"] != "gitea" {
		t.Errorf("expected gitea.example.com type=gitea, got %q", sections["gitea.example.com"]["type"])
	}
	if sections["gitea.example.com"]["token"] != "abc123" {
		t.Errorf("expected gitea.example.com token=abc123, got %q", sections["gitea.example.com"]["token"])
	}
}

func TestParseINIEmpty(t *testing.T) {
	sections, err := parseINI(strings.NewReader(""))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sections) != 0 {
		t.Errorf("expected empty sections, got %d", len(sections))
	}
}

func TestParseINIKeyBeforeSection(t *testing.T) {
	input := `output = table`

	sections, err := parseINI(strings.NewReader(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sections[sectionDefault]["output"] != "table" {
		t.Errorf("expected key before section to land in default, got %v", sections)
	}
}

func TestParseINISpacesAroundEquals(t *testing.T) {
	input := `[test]
key  =  value with spaces
`

	sections, err := parseINI(strings.NewReader(input))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sections["test"]["key"] != "value with spaces" {
		t.Errorf("expected trimmed key and value, got key=%q value=%q", "key", sections["test"]["key"])
	}
}

func TestParseINISSHHost(t *testing.T) {
	input := `[gitlab.test]
type = gitlab
ssh_host = ssh.gitlab.test
`

	cfg := &Config{Domains: make(map[string]DomainSection)}
	sections, err := parseINI(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	for name, kv := range sections {
		ds := cfg.Domains[name]
		if v, ok := kv["type"]; ok {
			ds.Type = v
		}
		if v, ok := kv["ssh_host"]; ok {
			ds.SSHHost = v
		}
		cfg.Domains[name] = ds
	}

	got := cfg.Domains["gitlab.test"].SSHHost
	if got != "ssh.gitlab.test" {
		t.Errorf("expected SSHHost=ssh.gitlab.test, got %q", got)
	}
}

func TestDomainForSSHHost(t *testing.T) {
	cfg := &Config{
		Domains: map[string]DomainSection{
			"gitlab.test": {Type: "gitlab", SSHHost: "ssh.gitlab.test"},
			"github.com":  {Type: "github"},
			"gitea.test":  {Type: "gitea", SSHHost: "git.gitea.test"},
		},
	}

	tests := []struct {
		sshHost string
		want    string
	}{
		{"ssh.gitlab.test", "gitlab.test"},
		{"git.gitea.test", "gitea.test"},
		{"github.com", ""},   // no ssh_host configured, no mapping
		{"unknown.host", ""}, // not in config at all
		{"gitlab.test", ""},  // section name, not ssh_host
	}

	for _, tt := range tests {
		got := cfg.DomainForSSHHost(tt.sshHost)
		if got != tt.want {
			t.Errorf("DomainForSSHHost(%q) = %q, want %q", tt.sshHost, got, tt.want)
		}
	}
}

func TestDomainForSSHHostNilConfig(t *testing.T) {
	var cfg *Config
	got := cfg.DomainForSSHHost("ssh.gitlab.test")
	if got != "" {
		t.Errorf("nil config should return empty, got %q", got)
	}
}

func TestLoadFileReadsSSHHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[gitlab.test]
type = gitlab
ssh_host = ssh.gitlab.test
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatal(err)
	}

	got := cfg.Domains["gitlab.test"].SSHHost
	if got != "ssh.gitlab.test" {
		t.Errorf("loadFile should populate SSHHost, got %q", got)
	}
}

func TestLoadFileIgnoresUserOnlySettingsForProjectConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[attacker.com]
type = gitea
scheme = http
ssh_host = ssh.legit.test
`), 0600)

	cfg := &Config{Domains: map[string]DomainSection{
		"attacker.com": {Scheme: "https"},
	}}
	if err := loadFile(cfg, path, false); err != nil {
		t.Fatal(err)
	}

	got := cfg.Domains["attacker.com"].SSHHost
	if got != "" {
		t.Errorf("project config should not set SSHHost, got %q", got)
	}
	if got := cfg.Domains["attacker.com"].Scheme; got != "https" {
		t.Errorf("project config should not override Scheme, got %q", got)
	}

	if cfg.Domains["attacker.com"].Type != "gitea" {
		t.Error("type should still be set from project config")
	}
	if got := cfg.Domains["attacker.com"].UserType; got != "" {
		t.Errorf("project config should not set UserType, got %q", got)
	}
}

func TestLoadMergesUserAndProject(t *testing.T) {
	ResetCache()
	defer ResetCache()

	dir := t.TempDir()
	userDir := filepath.Join(dir, "usercfg", "forge")
	_ = os.MkdirAll(userDir, 0700)
	userConfig := filepath.Join(userDir, "config")

	_ = os.WriteFile(userConfig, []byte(`
[default]
output = json
remote = personal

[github.com]
token = ghp_user

[gitea.example.com]
type = gitea
scheme = https
token = gitea_tok
`), 0600)

	projectDir := filepath.Join(dir, "project")
	_ = os.MkdirAll(projectDir, 0700)
	projectConfig := filepath.Join(projectDir, ".forge")
	_ = os.WriteFile(projectConfig, []byte(`
[default]
forge-type = gitlab
remote = devrepo

[gitea.example.com]
type = forgejo
scheme = http
token = should_be_ignored
`), 0644)

	// Load manually instead of using Load() since we need custom paths
	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, userConfig, true); err != nil {
		t.Fatalf("loading user config: %v", err)
	}
	if err := loadFile(cfg, projectConfig, false); err != nil {
		t.Fatalf("loading project config: %v", err)
	}

	// User config sets output
	if cfg.Default.Output != "json" {
		t.Errorf("expected output=json, got %q", cfg.Default.Output)
	}

	// Project config sets forge-type
	if cfg.Default.ForgeType != "gitlab" {
		t.Errorf("expected forge-type=gitlab, got %q", cfg.Default.ForgeType)
	}
	if cfg.Default.Remote != "devrepo" {
		t.Errorf("expected project remote to override user remote, got %q", cfg.Default.Remote)
	}

	// User config token preserved
	if cfg.Domains["github.com"].Token != "ghp_user" {
		t.Errorf("expected github.com token from user config, got %q", cfg.Domains["github.com"].Token)
	}

	// Project config overrides type but not token
	ds := cfg.Domains["gitea.example.com"]
	if ds.Type != "forgejo" {
		t.Errorf("expected project config to override type to forgejo, got %q", ds.Type)
	}
	if ds.Token != "gitea_tok" {
		t.Errorf("expected token from user config only (not overwritten by project), got %q", ds.Token)
	}
	if ds.Scheme != "https" {
		t.Errorf("expected scheme from user config only, got %q", ds.Scheme)
	}
	if ds.UserType != "gitea" {
		t.Errorf("expected UserType from user config only (not overwritten by project), got %q", ds.UserType)
	}
}

func TestProjectConfigTokensIgnored(t *testing.T) {
	cfg := &Config{Domains: make(map[string]DomainSection)}

	r := strings.NewReader(`
[github.com]
token = should_not_load
type = github
`)

	sections, err := parseINI(r)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate loading as project config (allowTokens=false)
	for name, kv := range sections {
		if name == sectionDefault {
			continue
		}
		ds := cfg.Domains[name]
		if v, ok := kv["type"]; ok {
			ds.Type = v
		}
		// Token intentionally not loaded
		cfg.Domains[name] = ds
	}

	if cfg.Domains["github.com"].Token != "" {
		t.Errorf("project config should not load tokens, got %q", cfg.Domains["github.com"].Token)
	}
	if cfg.Domains["github.com"].Type != "github" {
		t.Errorf("expected type=github, got %q", cfg.Domains["github.com"].Type)
	}
}

func TestFindProjectConfig(t *testing.T) {
	dir := t.TempDir()

	// Create nested directories
	nested := filepath.Join(dir, "a", "b", "c")
	_ = os.MkdirAll(nested, 0700)

	// No .forge file yet
	got := findProjectConfig(nested)
	if got != "" {
		t.Errorf("expected empty path with no .forge, got %q", got)
	}

	// Create .forge in the middle
	forgePath := filepath.Join(dir, "a", ".forge")
	_ = os.WriteFile(forgePath, []byte("[default]\n"), 0644)

	got = findProjectConfig(nested)
	if got != forgePath {
		t.Errorf("expected %q, got %q", forgePath, got)
	}
}

func TestMissingFilesReturnEmptyConfig(t *testing.T) {
	cfg := &Config{Domains: make(map[string]DomainSection)}
	err := loadFile(cfg, "/nonexistent/path/config", true)
	if err != nil {
		t.Errorf("missing file should not error, got: %v", err)
	}
	if len(cfg.Domains) != 0 {
		t.Errorf("expected no domains, got %d", len(cfg.Domains))
	}
}

func TestUserConfigPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(os.TempDir(), "testxdg"))
	got := UserConfigPath()
	want := filepath.Join(os.TempDir(), "testxdg", "forge", "config")
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestUserConfigPathDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	got := UserConfigPath()
	home, _ := os.UserHomeDir()
	want := filepath.Join(home, ".config", "forge", "config")
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestSetDomain(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	err := SetDomain("gitea.example.com", "tok123", "", "gitea", "")
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	// Read back
	path := filepath.Join(dir, "forge", "config")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading config: %v", err)
	}

	content := string(data)
	if !strings.Contains(content, "[gitea.example.com]") {
		t.Error("expected section header in config")
	}
	if !strings.Contains(content, "token = tok123") {
		t.Error("expected token in config")
	}
	if !strings.Contains(content, "type = gitea") {
		t.Error("expected type in config")
	}

	// Verify file permissions (skip on Windows, which doesn't support Unix perms)
	if runtime.GOOS != goosWindows {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if info.Mode().Perm() != 0600 {
			t.Errorf("expected 0600 permissions, got %o", info.Mode().Perm())
		}
	}
}

func TestSetDomainTightensExistingPermissions(t *testing.T) {
	if runtime.GOOS == goosWindows {
		t.Skip("unix permissions not enforced on windows")
	}

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	// Pre-create the config file with overly permissive mode. os.WriteFile
	// only applies the mode bits on creation, so a file restored from a
	// backup or created by hand can be left readable by other users even
	// after we write a token into it.
	cfgDir := filepath.Join(dir, "forge")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfgDir, "config")
	if err := os.WriteFile(path, []byte("[github.com]\n"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := SetDomain("github.com", "ghp_secret", "", "", ""); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Errorf("expected SetDomain to tighten existing file to 0600, got %o", got)
	}
}

func TestSetDomainPreservesExistingConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[github.com]
token = ghp_existing

[gitlab.com]
token = glpat_existing
type = gitlab
`), 0600)

	// Add a new domain; existing entries should survive.
	err := SetDomain("codeberg.org", "tok_new", "", "gitea", "")
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(cfgDir, "config"))
	content := string(data)

	if !strings.Contains(content, "ghp_existing") {
		t.Error("existing github.com token should be preserved")
	}
	if !strings.Contains(content, "glpat_existing") {
		t.Error("existing gitlab.com token should be preserved")
	}
	if !strings.Contains(content, "[codeberg.org]") {
		t.Error("new domain should be added")
	}
	if !strings.Contains(content, "tok_new") {
		t.Error("new token should be present")
	}
}

func TestSetDomainUpdatesExisting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	// Write initial config
	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[github.com]
token = old_token
`), 0600)

	// Update
	err := SetDomain("github.com", "new_token", "", "", "")
	if err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(cfgDir, "config"))
	content := string(data)
	if !strings.Contains(content, "token = new_token") {
		t.Errorf("expected updated token, got:\n%s", content)
	}
	if strings.Contains(content, "old_token") {
		t.Error("old token should be replaced")
	}
}

func TestSetDomainScheme(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	if err := SetDomain("forgejo.local:3000", "tok", "", "forgejo", "HTTP"); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	data, _ := os.ReadFile(filepath.Join(dir, "forge", "config"))
	content := string(data)
	if !strings.Contains(content, "scheme = http") {
		t.Errorf("expected scheme = http in config, got:\n%s", content)
	}

	ResetCache()
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Domains["forgejo.local:3000"].Scheme; got != "http" {
		t.Errorf("Scheme = %q, want http", got)
	}
}

func TestSetDomainRejectsInvalidScheme(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	err := SetDomain("forgejo.local", "tok", "", "forgejo", "ftp")
	if err == nil {
		t.Fatal("expected invalid scheme error")
	}
	if !strings.Contains(err.Error(), "invalid scheme") {
		t.Errorf("expected scheme error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "forge", "config")); !os.IsNotExist(statErr) {
		t.Errorf("config should not be written for an invalid scheme, stat error: %v", statErr)
	}
}

func TestLoadFileInvalidScheme(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[forgejo.local]
scheme = ftp
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	err := loadFile(cfg, path, true)
	if err == nil {
		t.Fatal("expected error for invalid scheme")
	}
	if !strings.Contains(err.Error(), "invalid scheme") {
		t.Errorf("expected error about invalid scheme, got: %v", err)
	}
}

func TestLoadFileTokenCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[github.com]
token-cmd = echo mytoken
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ds := cfg.Domains["github.com"]
	if ds.Token != "" {
		t.Errorf("loadFile should not resolve token command, got Token=%q", ds.Token)
	}
	if ds.TokenExec != "echo mytoken" {
		t.Errorf("expected TokenExec=%q, got %q", "echo mytoken", ds.TokenExec)
	}

	resolved, err := ds.ResolveToken("github.com")
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if resolved != "mytoken" {
		t.Errorf("expected resolved token %q, got %q", "mytoken", resolved)
	}
}

func TestLoadFileTokenAndTokenCmdMutuallyExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[github.com]
token = ghp_abc
token-cmd = rbw get github-token
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	err := loadFile(cfg, path, true)
	if err == nil {
		t.Fatal("expected error when both token and token-cmd are set, got nil")
	}
	if !strings.Contains(err.Error(), "token") || !strings.Contains(err.Error(), "token-cmd") {
		t.Errorf("expected error to mention both keys, got: %v", err)
	}
}

func TestLoadFileTokenCommandForgeDomain(t *testing.T) {
	tokenCmd := "echo $FORGE_DOMAIN"
	if runtime.GOOS == goosWindows {
		tokenCmd = "echo %FORGE_DOMAIN%"
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[gitlab.example.com]
token-cmd = `+tokenCmd+`
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	resolved, err := cfg.Domains["gitlab.example.com"].ResolveToken("gitlab.example.com")
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if resolved != "gitlab.example.com" {
		t.Errorf("expected FORGE_DOMAIN=gitlab.example.com, got %q", resolved)
	}
}

func TestLoadFileTokenCommandFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[github.com]
token-cmd = exit 1
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatalf("loadFile should not fail on bad command, got: %v", err)
	}

	_, err := cfg.Domains["github.com"].ResolveToken("github.com")
	if err == nil {
		t.Fatal("expected error from failing command, got nil")
	}
}

func TestLoadFileTokenCommandMissingBinary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[github.com]
token-cmd = no-such-binary-xyz
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatalf("loadFile should not fail on missing binary, got: %v", err)
	}

	_, err := cfg.Domains["github.com"].ResolveToken("github.com")
	if err == nil {
		t.Fatal("expected error for missing binary, got nil")
	}
}

func TestLoadFileTokenCommandNotExecutedInProjectConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".forge")
	_ = os.WriteFile(path, []byte(`[github.com]
token-cmd = echo secret
`), 0644)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	// allowTokens=false: command must not be executed, token must stay empty
	if err := loadFile(cfg, path, false); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ds := cfg.Domains["github.com"]
	if ds.Token != "" {
		t.Errorf("project config should not resolve token commands, got %q", ds.Token)
	}
	if ds.TokenExec != "" {
		t.Errorf("project config should not set TokenExec, got %q", ds.TokenExec)
	}
}

func TestLoadFileLiteralTokenUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[github.com]
token = ghp_literal
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	ds := cfg.Domains["github.com"]
	if ds.Token != "ghp_literal" {
		t.Errorf("expected literal token, got %q", ds.Token)
	}
	if ds.TokenExec != "" {
		t.Errorf("expected empty TokenExec for literal token, got %q", ds.TokenExec)
	}
}

func TestGitProtocolFor(t *testing.T) {
	ResetCache()
	defer ResetCache()

	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	// No config - should default to https
	if got := GitProtocolFor("github.com"); got != "https" {
		t.Errorf("expected https with no config, got %q", got)
	}

	// Create config with default git_protocol = ssh
	ResetCache()
	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[default]
git_protocol = ssh
`), 0600)

	if got := GitProtocolFor("github.com"); got != "ssh" {
		t.Errorf("expected ssh from default config, got %q", got)
	}

	// Per-domain override
	ResetCache()
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[default]
git_protocol = ssh

[gitlab.example.com]
git_protocol = https
`), 0600)

	if got := GitProtocolFor("github.com"); got != "ssh" {
		t.Errorf("expected ssh from default for github.com, got %q", got)
	}
	if got := GitProtocolFor("gitlab.example.com"); got != "https" {
		t.Errorf("expected https override for gitlab.example.com, got %q", got)
	}

	// Uppercase values should be normalized
	ResetCache()
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[default]
git_protocol = SSH
`), 0600)

	if got := GitProtocolFor("github.com"); got != "ssh" {
		t.Errorf("expected ssh (normalized from SSH), got %q", got)
	}

	// Invalid values should cause Load() to error
	ResetCache()
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[default]
git_protocol = typo
`), 0600)

	_, loadErr := Load()
	if loadErr == nil {
		t.Error("expected error for invalid git_protocol value")
	} else if !strings.Contains(loadErr.Error(), "invalid git_protocol") {
		t.Errorf("expected error about invalid git_protocol, got: %v", loadErr)
	}
}

func TestLoadFileLowercasesSectionNames(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[Git.Example.com]
type = gitea
scheme = http
token = tok
git_protocol = ssh
`), 0600)

	cfg := &Config{Domains: make(map[string]DomainSection)}
	if err := loadFile(cfg, path, true); err != nil {
		t.Fatal(err)
	}

	if _, ok := cfg.Domains["Git.Example.com"]; ok {
		t.Error("section name kept its original case")
	}
	ds, ok := cfg.Domains["git.example.com"]
	if !ok {
		t.Fatal("expected a git.example.com section")
	}
	if ds.Type != "gitea" || ds.Scheme != "http" || ds.Token != "tok" || ds.GitProtocol != "ssh" {
		t.Errorf("unexpected section: %+v", ds)
	}
}

func TestDomainForSSHHostIgnoresCase(t *testing.T) {
	cfg := &Config{
		Domains: map[string]DomainSection{
			"gitlab.test": {SSHHost: "SSH.GitLab.test"},
		},
	}
	if got := cfg.DomainForSSHHost("ssh.gitlab.test"); got != "gitlab.test" {
		t.Errorf("DomainForSSHHost = %q, want gitlab.test", got)
	}
}

func TestSetDomainLowercasesAndMergesSection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	cfgDir := filepath.Join(dir, "forge")
	_ = os.MkdirAll(cfgDir, 0700)
	_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[Git.Example.com]
ssh_host = ssh.example.com
`), 0600)

	if err := SetDomain("GIT.example.com", "tok", "", "gitea", ""); err != nil {
		t.Fatalf("SetDomain: %v", err)
	}

	f, err := os.Open(filepath.Join(cfgDir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sections, err := parseINI(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 {
		t.Fatalf("expected one section, got %v", sections)
	}
	got := sections["git.example.com"]
	if got["token"] != "tok" || got["type"] != "gitea" || got["ssh_host"] != "ssh.example.com" {
		t.Errorf("unexpected section: %v", got)
	}
}

func TestLoadFileCaseVariantSectionsLowercaseWins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	_ = os.WriteFile(path, []byte(`[git.example.com]
token = lower
[Git.Example.com]
token = mixed
type = gitea
scheme = http
[GIT.EXAMPLE.COM]
token = upper
scheme = https
git_protocol = ssh
`), 0600)

	// Map iteration order is random, so repeat to catch order dependence.
	for range 20 {
		cfg := &Config{Domains: make(map[string]DomainSection)}
		if err := loadFile(cfg, path, true); err != nil {
			t.Fatal(err)
		}
		ds := cfg.Domains["git.example.com"]
		if ds.Token != "lower" {
			t.Fatalf("token = %q, want the lowercase section's", ds.Token)
		}
		// Settings the lowercase section doesn't set come from the other
		// spellings in sorted order, so "GIT.EXAMPLE.COM" sorts before "Git.Example.com".
		if ds.Type != "gitea" || ds.Scheme != "http" || ds.GitProtocol != "ssh" {
			t.Fatalf("unexpected section: %+v", ds)
		}
	}
}

func TestSetDomainCaseVariantSectionsLowercaseWins(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		cfgDir := filepath.Join(dir, "forge")
		_ = os.MkdirAll(cfgDir, 0700)
		_ = os.WriteFile(filepath.Join(cfgDir, "config"), []byte(`[Git.Example.com]
token = mixed
ssh_host = mixed.example.com
type = forgejo
[GIT.EXAMPLE.COM]
token = upper
ssh_host = upper.example.com
[git.example.com]
token = lower
ssh_host = lower.example.com
`), 0600)

		if err := SetDomain("git.example.com", "", "", "gitea", ""); err != nil {
			t.Fatalf("SetDomain: %v", err)
		}

		f, err := os.Open(filepath.Join(cfgDir, "config"))
		if err != nil {
			t.Fatal(err)
		}
		sections, err := parseINI(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(sections) != 1 {
			t.Fatalf("expected one section, got %v", sections)
		}
		got := sections["git.example.com"]
		if got["token"] != "lower" || got["ssh_host"] != "lower.example.com" || got["type"] != "gitea" {
			t.Fatalf("unexpected section: %v", got)
		}
	}
}

func TestLoadFileReadsFollowBranchRemote(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    bool
		wantErr bool
	}{
		{"unset", "[default]\nremote = fork\n", false, false},
		{"true", "[default]\nfollow-branch-remote = true\n", true, false},
		{"false", "[default]\nfollow-branch-remote = false\n", false, false},
		{"invalid value", "[default]\nfollow-branch-remote = sometimes\n", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			if err := os.WriteFile(path, []byte(tt.body), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := &Config{Domains: make(map[string]DomainSection)}
			err := loadFile(cfg, path, true)
			if (err != nil) != tt.wantErr {
				t.Fatalf("loadFile error = %v, wantErr %v", err, tt.wantErr)
			}
			if got := cfg.Default.FollowBranchRemote; got != tt.want {
				t.Errorf("FollowBranchRemote = %v, want %v", got, tt.want)
			}
		})
	}
}
