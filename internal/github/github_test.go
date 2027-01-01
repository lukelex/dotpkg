package github

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallUpdateAndRemovePinnedSourceArchive(t *testing.T) {
	archive := tarGzip(t, map[string]tarFile{
		"hunk-deadbeef/bin/hunk-pager":             {contents: []byte("first"), mode: 0o755},
		"hunk-deadbeef/share/hunk/delta.gitconfig": {contents: []byte("[delta]"), mode: 0o644},
	})
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/lukelex/hunk/archive/deadbeef.tar.gz" {
			t.Fatalf("request path = %s", request.URL.Path)
		}
		_, _ = writer.Write(archive)
	}))
	defer server.Close()
	home := t.TempDir()
	client := New()
	client.HomeDir = home
	client.GitHubBase = server.URL
	client.HTTP = server.Client()
	spec := Spec{Name: "hunk", Repo: "lukelex/hunk", Ref: "deadbeef", Archive: "source", Sha256: digest(archive), Files: []File{
		{Source: "bin/hunk-pager", Target: "$HOME/.local/bin/hunk-pager"},
		{Source: "share/hunk/delta.gitconfig", Target: "$HOME/.local/share/hunk/delta.gitconfig"},
	}}
	artifact, err := client.Resolve(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	record, err := client.Install(context.Background(), spec, artifact, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if present, err := client.Installed(context.Background(), record); err != nil || !present {
		t.Fatalf("installed = %v, error = %v", present, err)
	}
	info, err := os.Stat(filepath.Join(home, ".local", "bin", "hunk-pager"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("installed executable = %v, error = %v", info, err)
	}
	if err := client.Remove(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "hunk-pager")); !os.IsNotExist(err) {
		t.Fatalf("removed file stat error = %v", err)
	}
}

func TestInstallRejectsChecksumTraversalAndSymlinks(t *testing.T) {
	archive := tarGzip(t, map[string]tarFile{"root/bin/tool": {contents: []byte("tool"), mode: 0o755}})
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = writer.Write(archive) }))
	defer server.Close()
	client := New()
	client.HomeDir = t.TempDir()
	client.HTTP = server.Client()
	spec := Spec{Name: "tool", Repo: "acme/tool", Ref: "0123456789abcdef", Archive: "source", Sha256: strings.Repeat("a", 64), Files: []File{{Source: "bin/tool", Target: "$HOME/.local/bin/tool"}}}
	_, err := client.Install(context.Background(), spec, Artifact{Address: server.URL, Sha256: spec.Sha256}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("checksum error = %v", err)
	}
	traversal := tarGzip(t, map[string]tarFile{"../outside": {contents: []byte("bad"), mode: 0o644}})
	_, err = readArchive(writeArchive(t, traversal))
	if err == nil || !strings.Contains(err.Error(), "traversal") {
		t.Fatalf("traversal error = %v", err)
	}
	symlink := tarGzip(t, map[string]tarFile{"root/bin/tool": {link: "../../outside"}})
	_, err = readArchive(writeArchive(t, symlink))
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink error = %v", err)
	}
}

func TestReadTarIgnoresPAXMetadataWhenSelectingArchiveRoot(t *testing.T) {
	archive := tarGzip(t, map[string]tarFile{
		"pax_global_header":                       {typeflag: tar.TypeXGlobalHeader},
		"hunk-4845407/bin/hunk-pager":             {contents: []byte("pager"), mode: 0o755},
		"hunk-4845407/bin/git-hunk":               {contents: []byte("git-hunk"), mode: 0o755},
		"hunk-4845407/share/hunk/delta.gitconfig": {contents: []byte("[delta]"), mode: 0o644},
	})
	entries, err := readArchive(writeArchive(t, archive))
	if err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]string{
		"bin/hunk-pager":             "pager",
		"bin/git-hunk":               "git-hunk",
		"share/hunk/delta.gitconfig": "[delta]",
	} {
		if got := string(entries[source].contents); got != want {
			t.Fatalf("%s = %q, want %q", source, got, want)
		}
	}
}

func TestReadTarRejectsGenuinelyMultipleRoots(t *testing.T) {
	archive := tarGzip(t, map[string]tarFile{
		"first/bin/tool":  {contents: []byte("first"), mode: 0o755},
		"second/bin/tool": {contents: []byte("second"), mode: 0o755},
	})
	_, err := readArchive(writeArchive(t, archive))
	if err == nil || !strings.Contains(err.Error(), "one top-level directory") {
		t.Fatalf("multiple root error = %v", err)
	}
}

func TestInstallRefusesUnmanagedAndModifiedTargets(t *testing.T) {
	archive := tarGzip(t, map[string]tarFile{"root/bin/tool": {contents: []byte("one"), mode: 0o755}})
	home := t.TempDir()
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { _, _ = writer.Write(archive) }))
	defer server.Close()
	client := New()
	client.HomeDir, client.HTTP = home, server.Client()
	spec := Spec{Name: "tool", Repo: "acme/tool", Ref: "abc123", Archive: "source", Sha256: digest(archive), Files: []File{{Source: "bin/tool", Target: "$HOME/.local/bin/tool"}}}
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", "tool"), []byte("user"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := client.Install(context.Background(), spec, Artifact{Address: server.URL, Sha256: spec.Sha256}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("unmanaged overwrite error = %v", err)
	}
	if err := os.Remove(filepath.Join(home, ".local", "bin", "tool")); err != nil {
		t.Fatal(err)
	}
	record, err := client.Install(context.Background(), spec, Artifact{Address: server.URL, Sha256: spec.Sha256}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", "tool"), []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = client.Install(context.Background(), spec, Artifact{Address: server.URL, Sha256: spec.Sha256}, &record, nil)
	if err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("modified update error = %v", err)
	}
}

func TestDirectoryMappingPreflight(t *testing.T) {
	archive := tarGzip(t, map[string]tarFile{
		"root/share/item":                {contents: []byte("file"), mode: 0o644},
		"root/share/plugins/nested/tool": {contents: []byte("tool"), mode: 0o755},
		"root/share-other/ignored":       {contents: []byte("ignore"), mode: 0o644},
	})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(archive) }))
	defer server.Close()
	client := New()
	client.HomeDir, client.HTTP, client.GitHubBase = t.TempDir(), server.Client(), server.URL
	spec := Spec{
		Name: "app", Repo: "acme/app", Ref: "v1", Archive: "source", Sha256: digest(archive),
		Directories: []File{{Source: "share", Target: "$HOME/assets"}},
	}
	artifact, err := client.Resolve(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	assets := filepath.Join(client.HomeDir, "assets")
	if err := os.Mkdir(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	plugins := filepath.Join(assets, "plugins")
	outside := t.TempDir()
	if err := os.Symlink(outside, plugins); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if _, err := client.Install(t.Context(), spec, artifact, nil, nil); err == nil {
			t.Fatal("expected installation to be rejected")
		}
		for _, name := range []string{filepath.Join(assets, "item"), filepath.Join(outside, "nested")} {
			if _, err := os.Stat(name); !os.IsNotExist(err) {
				t.Fatalf("unexpected write to %s: %v", name, err)
			}
		}
	}
	reject()
	if err := os.Remove(plugins); err != nil {
		t.Fatal(err)
	}
	spec.Directories[0].Source = "share/item"
	reject()
	spec.Directories[0].Source = "shar"
	reject()
	spec.Directories[0].Source = "share"
	if err := os.MkdirAll(filepath.Join(plugins, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(plugins, "nested/tool")
	if err := os.WriteFile(tool, []byte("user"), 0o644); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Remove(tool); err != nil {
		t.Fatal(err)
	}
	record, err := client.Install(t.Context(), spec, artifact, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(record.Files) != 2 || record.Files[1].Target != tool || record.Files[1].Directory != "share" {
		t.Fatalf("installed files = %#v", record.Files)
	}
	if info, err := os.Stat(tool); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("tool = %v, error = %v", info, err)
	}
	if err := os.WriteFile(tool, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := client.Remove(t.Context(), record); err == nil {
		t.Fatal("removed a modified directory")
	}
	if _, err := os.Stat(filepath.Join(assets, "item")); err != nil {
		t.Fatal(err)
	}
}

func TestRejectAmbiguousArchiveMembers(t *testing.T) {
	for _, name := range []string{"root/assets/..", "root/assets/./file", "root/assets//file", "root/assets/file/child", `root/assets\file`} {
		archive := tarGzip(t, map[string]tarFile{"root/assets/file": {}, name: {}})
		if _, err := readArchive(writeArchive(t, archive)); err == nil {
			t.Errorf("accepted archive member %s", name)
		}
	}
}

func TestResolveReleaseAssetWithoutGitHubAPI(t *testing.T) {
	client := New()
	client.GitHubBase = "https://github.example"
	artifact, err := client.Resolve(context.Background(), Spec{
		Name: "tool", Repo: "acme/tool", Ref: "v1.2.3", Archive: "tool.tar.gz", Sha256: strings.Repeat("a", 64),
		Files: []File{{Source: "bin/tool", Target: "$HOME/.local/bin/tool"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://github.example/acme/tool/releases/download/v1.2.3/tool.tar.gz"; artifact.Address != want {
		t.Fatalf("release asset URL = %q, want %q", artifact.Address, want)
	}
}

type tarFile struct {
	contents []byte
	mode     int64
	link     string
	typeflag byte
}

func tarGzip(t *testing.T, files map[string]tarFile) []byte {
	t.Helper()
	var result bytes.Buffer
	writer := gzip.NewWriter(&result)
	tarWriter := tar.NewWriter(writer)
	for name, file := range files {
		typeflag := file.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		header := &tar.Header{Name: name, Mode: file.mode, Size: int64(len(file.contents)), Typeflag: typeflag}
		if file.link != "" {
			header.Typeflag, header.Linkname, header.Size = tar.TypeSymlink, file.link, 0
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if len(file.contents) > 0 {
			if _, err := tarWriter.Write(file.contents); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}

func digest(contents []byte) string {
	value := sha256.Sum256(contents)
	return hex.EncodeToString(value[:])
}

func writeArchive(t *testing.T, contents []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
