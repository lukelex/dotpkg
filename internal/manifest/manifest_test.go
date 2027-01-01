package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurrentDotfilesManifestShape(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "dotfiles-packages.yaml")
	m, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Source(); got != "aur" {
		t.Fatalf("source = %q, want aur", got)
	}
	if !contains(m.PackageNames("common.packages.headless"), "git") {
		t.Fatal("common package git was not found")
	}
	if !contains(m.PackageNames("profiles.desktop.packages.desktop"), "google-chrome") {
		t.Fatal("desktop package google-chrome was not found")
	}
	if got := m.PackageOrigin("google-chrome"); got != "aur" {
		t.Fatalf("google-chrome origin = %q, want aur", got)
	}
	if got := m.PackageOrigin("git"); got != "aur" {
		t.Fatalf("git origin = %q, want aur", got)
	}
	if got := m.Value("profiles.desktop.packages.hyprland.hyprland.configs"); got == nil {
		t.Fatal("hyprland config metadata was not retained")
	}
}

func TestHostOverlayDeepMerge(t *testing.T) {
	directory := t.TempDir()
	base := filepath.Join(directory, "packages.yaml")
	overlay := filepath.Join(directory, "host.yaml")
	if err := os.WriteFile(base, []byte("source: aur\nprofiles:\n  desktop:\n    packages:\n      desktop:\n        base-package: {}\n      extras:\n        base-extra: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlay, []byte("profiles:\n  desktop:\n    packages:\n      extras:\n        host-extra: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(base, overlay)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.PackageNames("profiles.desktop.packages.desktop"), ","); got != "base-package" {
		t.Fatalf("base package names = %q", got)
	}
	if got := strings.Join(m.PackageNames("profiles.desktop.packages.extras"), ","); got != "base-extra,host-extra" {
		t.Fatalf("merged extra package names = %q", got)
	}
}

func TestAddPackageWritesTargetManifest(t *testing.T) {
	source := filepath.Join("..", "..", "testdata", "dotfiles-packages.yaml")
	target := filepath.Join(t.TempDir(), "packages.yaml")
	contents, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(target, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.AddPackage(target, "profiles.desktop.packages.desktop", "test-package"); err != nil {
		t.Fatal(err)
	}
	m, err = Load(target, "")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(m.PackageNames("profiles.desktop.packages.desktop"), "test-package") {
		t.Fatal("added package was not written")
	}
}

func TestResourceMetadataIsRetainedAndQueryable(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "dotfiles-packages.yaml")
	m, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	groups := m.MetadataStrings("common.packages", "groups")
	if !contains(groups, "docker") {
		t.Fatalf("groups = %#v", groups)
	}
	configs := m.MetadataStrings("profiles.desktop.packages.i3", "configs")
	if !contains(configs, "linux/xinitrc:$HOME/.xinitrc") {
		t.Fatalf("configs = %#v", configs)
	}
	services := m.ServiceNames("profiles.desktop.packages.desktop", "system")
	if !contains(services, "bluetooth") {
		t.Fatalf("services = %#v", services)
	}
}

func TestManifestValidationRejectsMalformedConsumedFields(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "config mapping",
			data: `source: aur
common:
  packages:
    headless:
      git:
        configs: [not-a-mapping]
`,
			want: "source:target",
		},
		{
			name: "service scope",
			data: `source: aur
profiles:
  desktop:
    packages:
      desktop:
        tool:
          services:
            session: [tool.service]
`,
			want: "not a supported service scope",
		},
		{
			name: "custom service",
			data: `source: aur
resources:
  services:
    - name: custom.service
      scope: session
`,
			want: "scope must be system or user",
		},
		{
			name: "option default",
			data: `source: aur
profiles:
  desktop:
    options:
      optional:
        default: maybe
`,
			want: "default must be a boolean",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "packages.yaml")
			if err := os.WriteFile(path, []byte(test.data), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path, "")
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestManifestValidationPreservesUnknownPackageMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packages.yaml")
	contents := []byte(`source: aur
common:
  packages:
    headless:
      git:
        description: managed elsewhere
`)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, ""); err != nil {
		t.Fatal(err)
	}
}

func TestExecutableLinkPrefixIsOptional(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packages.yaml")
	contents := []byte(`source: repo
resources:
  executable_links:
    - source: linux/scripts
      target: /usr/local/bin
`)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	links := m.ExecutableLinkCollections("desktop", nil)
	if len(links) != 1 || links[0].Prefix != "" {
		t.Fatalf("executable links = %#v", links)
	}
}

func TestAppImagePackageMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packages.yaml")
	contents := []byte(`source: repo
profiles:
  desktop:
    packages:
      desktop:
        tool:
          source: appimage
          address: https://github.com/acme/tool/releases/download/v1.2.3/tool.AppImage
          target: $HOME/.local/bin/tool
          sha256: ` + strings.Repeat("a", 64) + `
`)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := m.AppImage("tool")
	if !ok || spec.Address == "" || spec.Target != "$HOME/.local/bin/tool" || spec.Sha256 != strings.Repeat("a", 64) {
		t.Fatalf("AppImage spec = %#v, found = %v", spec, ok)
	}
	if got := m.PackageOrigin("tool"); got != "appimage" {
		t.Fatalf("origin = %q", got)
	}
}

func TestAppImageValidationRejectsMalformedDigest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packages.yaml")
	contents := []byte(`source: repo
common:
  packages:
    headless:
      tool:
        source: appimage
        address: https://example.invalid/tool.AppImage
        sha256: not-a-digest
`)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path, "")
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("error = %v", err)
	}
}

func TestAppImageValidationRejectsUnpinnedAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packages.yaml")
	contents := []byte(`source: repo
common:
  packages:
    headless:
      tool:
        source: appimage
        address: https://example.invalid/releases/latest/tool.AppImage
`)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, ""); err == nil || !strings.Contains(err.Error(), "pin a release") {
		t.Fatalf("error = %v", err)
	}
}

func TestGitHubPackageMetadataAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "packages.yaml")
	contents := []byte(`source: repo
profiles:
  server:
    packages:
      headless:
        hunk:
          source: github
          repo: lukelex/hunk
          ref: 0123456789abcdef0123456789abcdef01234567
          archive: source
          sha256: ` + strings.Repeat("a", 64) + `
          files:
            - source: bin/hunk-pager
              target: $HOME/.local/bin/hunk-pager
`)
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := m.GitHub("hunk")
	if !ok || spec.Repo != "lukelex/hunk" || len(spec.Files) != 1 || spec.Files[0].Target != "$HOME/.local/bin/hunk-pager" {
		t.Fatalf("GitHub spec = %#v, found = %v", spec, ok)
	}
	if got := m.PackageOrigin("hunk"); got != "github" {
		t.Fatalf("origin = %q", got)
	}
}

func TestGitHubDirectoryMappings(t *testing.T) {
	base := githubManifest("ref: v1.0.0\nsha256: " + strings.Repeat("a", 64))
	dirOnly := strings.Replace(base, "files:", "directories:", 1)
	for _, tc := range []struct {
		name, yaml string
		valid      bool
	}{
		{"directory only", dirOnly, true},
		{"mixed", base + "        directories: [{source: share/hunk, target: $HOME/share/hunk}]\n", true},
		{"empty list", base + "        directories: []\n", false},
		{"missing target", base + "        directories: [{source: share/hunk}]\n", false},
		{"traversal", strings.Replace(dirOnly, "source: bin/", "source: ../", 1), false},
		{"outside home", strings.Replace(dirOnly, "$HOME", "/opt", 1), false},
		{"duplicate", base + "        directories: [{source: share, target: $HOME/.local/bin/hunk-pager}]\n", false},
		{"overlap", base + "        directories: [{source: share, target: $HOME/.local}]\n", false},
		{"nested directories", base + "        directories: [{source: a, target: $HOME/assets}, {source: b, target: $HOME/assets/b}]\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "manifest.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			m, err := Load(path, "")
			if !tc.valid {
				if err == nil {
					t.Fatal("expected invalid directory mapping")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if spec, ok := m.GitHub("hunk"); !ok || len(spec.Directories) != 1 {
				t.Fatalf("GitHub spec = %#v", spec)
			}
		})
	}
}

func TestGitHubValidationRejectsFloatingUnsafeAndIncompleteMetadata(t *testing.T) {
	for name, contents := range map[string]string{
		"floating-ref": githubManifest(`ref: main
sha256: ` + strings.Repeat("a", 64) + `
`),
		"unsafe-target": githubManifest(`ref: v1.2.3
sha256: ` + strings.Repeat("a", 64) + `
files:
  - source: ../bin/hunk-pager
    target: /usr/local/bin/hunk-pager
`),
		"missing-checksum": githubManifest(`ref: v1.2.3
`),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "packages.yaml")
			if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path, ""); err == nil {
				t.Fatal("manifest unexpectedly validated")
			}
		})
	}
}

func githubManifest(overrides string) string {
	overrides = strings.TrimSuffix(overrides, "\n")
	overrides = strings.ReplaceAll(overrides, "\n", "\n        ")
	return `source: repo
common:
  packages:
    headless:
      hunk:
        source: github
        repo: lukelex/hunk
        archive: source
        files:
          - source: bin/hunk-pager
            target: $HOME/.local/bin/hunk-pager
` + "        " + overrides + "\n"
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
