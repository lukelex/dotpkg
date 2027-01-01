// Package github installs mapped files and directories from pinned GitHub archives.
package github

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// File maps an archive path to a target under the user's home.
type File struct {
	Source string
	Target string
}

// Spec describes the pinned GitHub archive and files to install.
type Spec struct {
	Name        string
	Repo        string
	Ref         string
	Archive     string
	Sha256      string
	Files       []File
	Directories []File
}

// Artifact describes an artifact supplied by a release.
type Artifact struct {
	Address string
	Repo    string
	Ref     string
	Archive string
	Sha256  string
}

// InstalledFile describes a file installed on the host.
type InstalledFile struct {
	Source    string
	Target    string
	Digest    string
	Directory string // Source directory of a recursive mapping, empty for explicit files.
}

// Record describes a managed installation.
type Record struct {
	Name    string
	Repo    string
	Ref     string
	Archive string
	Sha256  string
	Files   []InstalledFile
}

// System is the interface reconciliation uses to manage GitHub artifacts.
type System interface {
	Resolve(context.Context, Spec) (Artifact, error)
	Installed(context.Context, Record) (bool, error)
	Install(context.Context, Spec, Artifact, *Record, func(Record) error) (Record, error)
	Remove(context.Context, Record) error
}

// Client resolves and manages downloadable artifacts.
type Client struct {
	HTTP       *http.Client
	HomeDir    string
	GitHubBase string
}

// New creates a new instance with default settings.
func New() *Client {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return &Client{HTTP: &http.Client{Timeout: 30 * time.Second}, HomeDir: home, GitHubBase: "https://github.com"}
}

// Resolve resolves the release metadata for an artifact.
func (c *Client) Resolve(_ context.Context, spec Spec) (Artifact, error) {
	if err := validateSpec(spec); err != nil {
		return Artifact{}, err
	}
	base := strings.TrimRight(c.GitHubBase, "/")
	if base == "" {
		base = "https://github.com"
	}
	address := base + "/" + spec.Repo
	if spec.Archive == "source" {
		address += "/archive/" + spec.Ref + ".tar.gz"
	} else {
		address += "/releases/download/" + spec.Ref + "/" + spec.Archive
	}
	return Artifact{Address: address, Repo: spec.Repo, Ref: spec.Ref, Archive: spec.Archive, Sha256: strings.ToLower(spec.Sha256)}, nil
}

// Installed reports whether the artifact is installed.
func (c *Client) Installed(_ context.Context, record Record) (bool, error) {
	return c.checkFiles(record, false)
}

// During repair or rollback, some files may already be absent. Check every
// remaining file before allowing any writes or removals.
func (c *Client) checkUnmodified(record Record) error {
	_, err := c.checkFiles(record, true)
	return err
}

func (c *Client) checkFiles(record Record, allowMissing bool) (bool, error) {
	if err := validateRecord(record); err != nil {
		return false, err
	}
	for _, file := range record.Files {
		if err := c.validateTarget(file.Target); err != nil {
			return false, err
		}
		info, err := os.Lstat(file.Target)
		if os.IsNotExist(err) {
			if allowMissing {
				continue
			}
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("stat GitHub file %s: %w", file.Target, err)
		}
		if info.Mode().IsRegular() {
			digest, err := fileDigest(file.Target)
			if err != nil {
				return false, err
			}
			if digest == file.Digest {
				continue
			}
		}
		if allowMissing {
			return false, fmt.Errorf("refusing to change modified GitHub file %s", file.Target)
		}
		return false, nil
	}
	return true, nil
}

// Install calls beforeWrite with the complete verified file list before changing
// any target, so even an interrupted directory update can be recovered.
func (c *Client) Install(ctx context.Context, spec Spec, artifact Artifact, previous *Record, beforeWrite func(Record) error) (Record, error) {
	if err := validateSpec(spec); err != nil {
		return Record{}, err
	}
	if artifact.Address == "" || artifact.Sha256 == "" {
		return Record{}, errors.New("GitHub artifact is not resolved")
	}
	archive, err := c.download(ctx, spec, artifact)
	if err != nil {
		return Record{}, err
	}
	defer os.Remove(archive)
	entries, err := readArchive(archive)
	if err != nil {
		return Record{}, fmt.Errorf("read GitHub artifact %s: %w", spec.Name, err)
	}
	files, err := expandMappings(spec, entries, c.HomeDir)
	if err != nil {
		return Record{}, fmt.Errorf("extract GitHub artifact %s: %w", spec.Name, err)
	}
	previousTargets := make(map[string]struct{})
	if previous != nil {
		if err := c.checkUnmodified(*previous); err != nil {
			return Record{}, err
		}
		for _, file := range previous.Files {
			previousTargets[file.Target] = struct{}{}
		}
	}
	for i, file := range files {
		if err := c.validateTarget(file.Target); err != nil {
			return Record{}, err
		}
		if _, err := os.Lstat(file.Target); err == nil {
			if _, managed := previousTargets[file.Target]; !managed {
				return Record{}, fmt.Errorf("refusing to overwrite unmanaged GitHub target: %s", file.Target)
			}
		} else if !os.IsNotExist(err) {
			return Record{}, fmt.Errorf("stat GitHub target %s: %w", file.Target, err)
		}
		digest := sha256.Sum256(entries[file.Source].contents)
		files[i].Digest = hex.EncodeToString(digest[:])
	}
	record := Record{Name: spec.Name, Repo: spec.Repo, Ref: spec.Ref, Archive: spec.Archive, Sha256: artifact.Sha256, Files: files}
	if beforeWrite != nil {
		if err := beforeWrite(record); err != nil {
			return Record{}, err
		}
	}
	for _, file := range files {
		entry := entries[file.Source]
		if err := installFile(file.Target, entry.contents, entry.mode); err != nil {
			return Record{}, fmt.Errorf("install GitHub file %s: %w", file.Target, err)
		}
	}
	return record, nil
}

// Remove removes the requested managed item.
func (c *Client) Remove(_ context.Context, record Record) error {
	if err := c.checkUnmodified(record); err != nil {
		return err
	}
	for _, file := range record.Files {
		if err := os.Remove(file.Target); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove GitHub file %s: %w", file.Target, err)
		}
	}
	return nil
}

func (c *Client) download(ctx context.Context, spec Spec, artifact Artifact) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, artifact.Address, nil)
	if err != nil {
		return "", fmt.Errorf("create GitHub download request: %w", err)
	}
	response, err := c.client().Do(request)
	if err != nil {
		return "", fmt.Errorf("download GitHub artifact %s: %w", spec.Name, err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("download GitHub artifact %s: HTTP %s", spec.Name, response.Status)
	}
	file, err := os.CreateTemp("", ".dotpkg-github-*")
	if err != nil {
		return "", fmt.Errorf("create GitHub archive temporary file: %w", err)
	}
	name := file.Name()
	digest := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(file, digest), response.Body)
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		os.Remove(name)
		if copyErr != nil {
			return "", fmt.Errorf("write GitHub artifact %s: %w", spec.Name, copyErr)
		}
		return "", fmt.Errorf("close GitHub artifact %s: %w", spec.Name, closeErr)
	}
	got := hex.EncodeToString(digest.Sum(nil))
	if got != strings.ToLower(artifact.Sha256) {
		os.Remove(name)
		return "", fmt.Errorf("GitHub artifact %s digest mismatch: got %s, want sha256:%s", spec.Name, got, artifact.Sha256)
	}
	return name, nil
}

func (c *Client) validateTarget(target string) error {
	if c.HomeDir == "" {
		return errors.New("cannot determine home directory for GitHub target")
	}
	if !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return fmt.Errorf("invalid GitHub target: %s", target)
	}
	home, err := filepath.Abs(c.HomeDir)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(home, target)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("GitHub target must be inside home directory: %s", target)
	}
	// The immediate parent may not exist yet. Check each existing ancestor
	// before MkdirAll can follow a symlink out of the mapped tree.
	parent := home
	for _, component := range strings.Split(filepath.Dir(relative), string(os.PathSeparator)) {
		parent = filepath.Join(parent, component)
		info, err := os.Lstat(parent)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("GitHub target parent is not a real directory: %s", parent)
		}
	}
	return nil
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

type archiveEntry struct {
	contents []byte
	mode     os.FileMode
}

func readArchive(name string) (map[string]archiveEntry, error) {
	contents, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(contents, []byte("PK\x03\x04")) {
		return readZip(name)
	}
	reader := bytes.NewReader(contents)
	if len(contents) >= 2 && contents[0] == 0x1f && contents[1] == 0x8b {
		gzipReader, err := gzip.NewReader(reader)
		if err != nil {
			return nil, err
		}
		defer gzipReader.Close()
		return readTar(tar.NewReader(gzipReader))
	}
	return readTar(tar.NewReader(reader))
}

func readTar(reader *tar.Reader) (map[string]archiveEntry, error) {
	entries := make(map[string]archiveEntry)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if tarMetadataHeader(header.Typeflag) {
			continue
		}
		name, err := archiveName(header.Name)
		if err != nil {
			return nil, err
		}
		if header.Typeflag == tar.TypeSymlink || header.Typeflag == tar.TypeLink {
			return nil, fmt.Errorf("archive contains a symlink: %s", name)
		}
		if header.FileInfo().IsDir() {
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			return nil, fmt.Errorf("archive contains a non-regular file: %s", name)
		}
		if _, duplicate := entries[name]; duplicate {
			return nil, fmt.Errorf("duplicate archive file: %s", name)
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
		entries[name] = archiveEntry{contents: body, mode: header.FileInfo().Mode()}
	}
	return stripArchiveRoot(entries)
}

func tarMetadataHeader(typeflag byte) bool {
	return typeflag == tar.TypeXGlobalHeader || typeflag == tar.TypeXHeader
}

func readZip(name string) (map[string]archiveEntry, error) {
	reader, err := zip.OpenReader(name)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	entries := make(map[string]archiveEntry)
	for _, file := range reader.File {
		entryName, err := archiveName(file.Name)
		if err != nil {
			return nil, err
		}
		mode := file.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("archive contains a symlink: %s", entryName)
		}
		if file.FileInfo().IsDir() {
			continue
		}
		if !mode.IsRegular() {
			return nil, fmt.Errorf("archive contains a non-regular file: %s", entryName)
		}
		if _, duplicate := entries[entryName]; duplicate {
			return nil, fmt.Errorf("duplicate archive file: %s", entryName)
		}
		body, err := file.Open()
		if err != nil {
			return nil, err
		}
		contents, readErr := io.ReadAll(body)
		closeErr := body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		entries[entryName] = archiveEntry{contents: contents, mode: mode}
	}
	return stripArchiveRoot(entries)
}

func archiveName(value string) (string, error) {
	value = strings.TrimSuffix(strings.ReplaceAll(value, "\\", "/"), "/")
	if value == "" {
		return "", errors.New("archive contains an empty path")
	}
	if !safeRelativeFile(value) {
		return "", fmt.Errorf("archive path traversal: %s", value)
	}
	return value, nil
}

func stripArchiveRoot(entries map[string]archiveEntry) (map[string]archiveEntry, error) {
	result := make(map[string]archiveEntry, len(entries))
	var root string
	for name, entry := range entries {
		first, source, ok := strings.Cut(name, "/")
		if !ok || (root != "" && root != first) {
			return nil, errors.New("archive must contain one top-level directory")
		}
		root = first
		result[source] = entry
	}
	for name := range result {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if _, file := result[parent]; file {
				return nil, fmt.Errorf("archive path is both a file and a directory: %s", parent)
			}
		}
	}
	return result, nil
}

func expandMappings(spec Spec, entries map[string]archiveEntry, home string) ([]InstalledFile, error) {
	var files []InstalledFile
	for _, mapping := range spec.Files {
		if _, ok := entries[mapping.Source]; !ok {
			return nil, fmt.Errorf("declared archive file is missing: %s", mapping.Source)
		}
		files = append(files, InstalledFile{Source: mapping.Source, Target: expandHome(mapping.Target, home)})
	}
	for _, dir := range spec.Directories {
		start := len(files)
		target := expandHome(dir.Target, home)
		for source := range entries {
			if relative, ok := strings.CutPrefix(source, dir.Source+"/"); ok {
				files = append(files, InstalledFile{
					Source: source, Directory: dir.Source,
					Target: filepath.Join(target, filepath.FromSlash(relative)),
				})
			}
		}
		if len(files) == start {
			return nil, fmt.Errorf("declared archive directory is missing or empty: %s", dir.Source)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Target < files[j].Target })
	for i := 1; i < len(files); i++ {
		if files[i-1].Target == files[i].Target {
			return nil, fmt.Errorf("duplicate GitHub target: %s", files[i].Target)
		}
	}
	return files, nil
}

func installFile(target string, contents []byte, mode os.FileMode) error {
	if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("refusing to replace non-regular target: %s", target)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(target), ".dotpkg-github-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if _, err := temporary.Write(contents); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode.Perm()); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, target)
}

func fileDigest(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func expandHome(value, home string) string {
	if relative, ok := strings.CutPrefix(value, "$HOME/"); ok {
		return filepath.Join(home, relative)
	}
	return value
}

func validateSpec(spec Spec) error {
	if spec.Name == "" || spec.Repo == "" || spec.Ref == "" || spec.Archive == "" || len(spec.Files)+len(spec.Directories) == 0 {
		return errors.New("incomplete GitHub artifact specification")
	}
	parts := strings.Split(spec.Repo, "/")
	if len(parts) != 2 || !safeGitHubComponent(parts[0]) || !safeGitHubComponent(parts[1]) || !safeGitHubComponent(spec.Ref) {
		return errors.New("invalid GitHub repository or ref")
	}
	if len(spec.Sha256) != 64 {
		return errors.New("GitHub artifact requires a SHA-256 checksum")
	}
	if _, err := hex.DecodeString(spec.Sha256); err != nil {
		return errors.New("GitHub artifact has an invalid SHA-256 checksum")
	}
	if spec.Archive != "source" && (strings.Contains(spec.Archive, "/") || strings.Contains(spec.Archive, "\\") || spec.Archive == "." || spec.Archive == "..") {
		return errors.New("GitHub release asset must be a file name")
	}
	for _, file := range slices.Concat(spec.Files, spec.Directories) {
		if !safeRelativeFile(file.Source) || file.Target == "" {
			return errors.New("GitHub artifact has an unsafe file mapping")
		}
	}
	return nil
}

func safeGitHubComponent(value string) bool {
	if value == "" || strings.HasPrefix(value, ".") || strings.HasSuffix(value, ".") {
		return false
	}
	for _, character := range value {
		if !((character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9') || character == '-' || character == '_' || character == '.') {
			return false
		}
	}
	return true
}

func safeRelativeFile(value string) bool {
	if value == "" || strings.HasPrefix(value, "/") || strings.ContainsAny(value, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validateRecord(record Record) error {
	if record.Name == "" || record.Repo == "" || record.Ref == "" || record.Archive == "" || len(record.Sha256) != 64 || len(record.Files) == 0 {
		return errors.New("invalid managed GitHub artifact record")
	}
	for _, file := range record.Files {
		if file.Source == "" || file.Target == "" || len(file.Digest) != 64 {
			return errors.New("invalid managed GitHub artifact file record")
		}
	}
	return nil
}

var _ System = (*Client)(nil)
