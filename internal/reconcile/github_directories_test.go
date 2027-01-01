package reconcile

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	githubsource "github.com/lukelex/dotpkg/internal/github"
	"github.com/lukelex/dotpkg/internal/recovery"
	"github.com/lukelex/dotpkg/internal/state"
)

func githubRelease(t *testing.T, version, plugin string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range []string{"bin/app", "share/app/shell.qml", "share/app/plugins/" + plugin, "share/app-old/extra"} {
		file, err := w.Create("release/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte(version)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGitHubDirectoryLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	releases := map[string][]byte{
		"v1": githubRelease(t, "v1", "old.qml"),
		"v2": githubRelease(t, "v2", "$HOME.qml"),
	}
	var downloads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/acme/app/releases/download/"), "/app.zip")
		if body, ok := releases[ref]; ok {
			_, _ = w.Write(body)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := githubsource.New()
	client.GitHubBase, client.HTTP = server.URL, server.Client()
	opts := Options{
		ManifestPath: filepath.Join(home, "manifest.yaml"), StatePath: filepath.Join(home, "state.yaml"),
		Profile: "server", Yes: true, GitHubSystem: client,
	}
	backend := &fakeBackend{installed: map[string]bool{}}
	writeManifest := func(version, target, extra string) {
		t.Helper()
		body := fmt.Sprintf(`source: repo
profiles:
  server:
    packages:
      headless:
        app:
          source: github
          repo: acme/app
          ref: %s
          archive: app.zip
          sha256: %x
          files:
            - {source: bin/app, target: $HOME/bin/app}
          directories:
            - {source: share/app, target: $HOME/%s}
`, version, sha256.Sum256(releases[version]), target)
		if err := os.WriteFile(opts.ManifestPath, []byte(body+extra), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	syncApp := func() state.GitHubArtifact {
		t.Helper()
		if err := Sync(t.Context(), opts, backend); err != nil {
			t.Fatal(err)
		}
		s, err := state.Load(opts.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		return s.GitHubArtifacts()["app"]
	}
	check := func(name, want string) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(home, name))
		if want == "" && os.IsNotExist(err) {
			return
		}
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	writeManifest("v1", "assets", "")
	opts.DryRun = true
	syncApp()
	check("assets/shell.qml", "")
	opts.DryRun = false
	v1 := syncApp()
	if len(v1.Files) != 3 || v1.Files[0].Directory != "share/app" || v1.Files[2].Directory != "" {
		t.Fatalf("unexpected file ownership: %#v", v1.Files)
	}
	syncApp()
	if downloads.Load() != 1 {
		t.Fatalf("downloads after dry run, install and repeat = %d", downloads.Load())
	}
	check("assets/plugins/old.qml", "v1")
	if err := os.WriteFile(filepath.Join(home, "assets/local"), []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A subsequent artifact failure must restore both replaced and stale files.
	writeManifest("v2", "assets", `        zzz:
          source: github
          repo: acme/app
          ref: bad
          archive: app.zip
          sha256: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
          directories: [{source: share/app, target: $HOME/other}]
`)
	if err := Sync(t.Context(), opts, backend); err == nil || !strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "recovery required") {
		t.Fatalf("expected rollback after missing release, got %v", err)
	}
	check("assets/plugins/old.qml", "v1")
	check("assets/plugins/$HOME.qml", "")
	check("bin/app", "v1")
	check("assets/local", "user")
	writeManifest("v2", "assets", "")
	v2 := syncApp()
	check("assets/plugins/old.qml", "")
	check("assets/plugins/$HOME.qml", "v2")
	check("assets/shell.qml", "v2")

	// Replay a pending journal after the new state reached disk.
	journal := recovery.New(opts.StatePath, opts.Profile, recovery.Packages{}, recovery.Packages{})
	journal.GitHub.Installed = []recovery.GitHubArtifact{recoveryGitHubRecord(stateGitHubRecord("app", v2))}
	journal.GitHub.Removed = []recovery.GitHubArtifact{recoveryGitHubRecord(stateGitHubRecord("app", v1))}
	if err := journal.Write(); err != nil {
		t.Fatal(err)
	}
	if err := Recover(t.Context(), opts, backend); err != nil {
		t.Fatal(err)
	}
	check("assets/plugins/old.qml", "v1")
	check("assets/plugins/$HOME.qml", "")
	s, err := state.Load(opts.StatePath)
	if err != nil || !reflect.DeepEqual(s.GitHubArtifacts()["app"], v1) {
		t.Fatalf("recovery did not restore file ownership: %v", err)
	}

	// Only one file was replaced before interruption. The other files still
	// have their original digests or have not yet been created.
	if err := journal.Write(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "assets/shell.qml"), []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Recover(t.Context(), opts, backend); err != nil {
		t.Fatal(err)
	}
	check("assets/shell.qml", "v1")
	check("assets/plugins/old.qml", "v1")
	check("bin/app", "v1")

	writeManifest("v1", "moved", "")
	syncApp()
	check("assets/shell.qml", "")
	check("moved/shell.qml", "v1")
	if err := os.Remove(filepath.Join(home, "moved/shell.qml")); err != nil {
		t.Fatal(err)
	}
	syncApp()
	check("moved/shell.qml", "v1")
	if err := os.WriteFile(opts.ManifestPath, []byte("source: repo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Clean(t.Context(), opts, backend); err != nil {
		t.Fatal(err)
	}
	check("bin/app", "")
	check("moved/shell.qml", "")
	check("moved/plugins/old.qml", "")
	check("assets/local", "user")
}
