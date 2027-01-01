<p align="center">
  <img src="assets/dotpkg.svg" alt="dotpkg logo" width="112">
</p>

<h1 align="center">dotpkg</h1>

`dotpkg` is a standalone, manifest-driven Linux package reconciler extracted
from [lukelex/dotfiles](https://github.com/lukelex/dotfiles). It makes package
installation reproducible, reviewable, and safe to integrate into larger Linux
provisioning workflows without requiring the full dotfiles repository.

## High-level mechanisms

- **Manifest selection:** YAML manifests describe common packages, desktop or
  server profiles, optional selections, package origins, host overlays, and
  compatible metadata for other dotfiles stages.
- **Reconciliation:** The planner compares declared packages with the installed
  system and managed ownership state, producing adopt, install, and remove
  changes. Removal and `clean` are restricted to packages previously recorded
  as managed; unrelated installed packages are never removed.
- **State preservation:** Package ownership, selections, profile, host, and
  manifest identity are recorded atomically. State migrations are versioned and
  preserve unrelated fields, while the previous state is retained as a `.bak`
  backup.
- **Backend isolation:** Distribution-specific behavior lives behind a backend
  factory and interface. The current Arch backend uses `pacman`, `yay`, and the
  AUR RPC; Debian/Ubuntu (`apt`) and Fedora/RHEL (`dnf`) backends are also
  available without changing manifest or planning logic. AUR packages are
  intentionally unsupported on the Debian and Fedora backends.
- **Safe execution:** Plans can be inspected before application, updates are
  serialized with lock-owner diagnostics, and command and network operations
  are bounded by timeouts. Package changes use a crash-recovery journal with
  compensating operations and can be resumed with `dotpkg recover`.
- **Diagnostics and automation:** `doctor` reports package, availability,
  state, group, config, service, and backend problems. Plans and diagnostics
  support machine-readable JSON, with the plan format versioned in
  [`schema/plan-v1.json`](schema/plan-v1.json).
- **Reproducible releases:** Release artifacts are static Linux binaries for
  amd64 and arm64 and are published with SHA256 checksums.

## Scope

The standalone command owns package reconciliation by default. With
`--resources`, it can also reconcile the explicitly declared groups,
configuration links, executable links, directories, and systemd services used by the dotfiles integration.
Those resource operations are safety-checked and tracked in shared state, but
dotpkg does not attempt to manage arbitrary files, shell configuration, or
unrelated dotfiles resources. Existing manifest metadata that belongs to other
stages is preserved rather than redesigned.

The dotfiles adapter also exposes `--packages-only` when it needs to stop after
the package stage. Package changes are previewed with `plan` or `diff`; resource
changes can be included in the same plan with `--resources`.

## Quick start

```sh
dotpkg init
dotpkg validate --profile desktop
dotpkg plan --profile desktop
dotpkg sync --profile desktop --yes
dotpkg doctor --profile desktop
```

`dotpkg init` creates `~/.config/dotpkg/package.yaml` and
`~/.config/dotpkg/state.yaml` (or the equivalent `XDG_CONFIG_HOME` directory)
without overwriting existing files. Once initialized, commands automatically
use those files. `--manifest` and `--state-file` remain explicit overrides.

### User configuration discovery

Manifest resolution uses the following order:

1. `--manifest PATH`
2. `DOTPKG_MANIFEST`
3. `$XDG_CONFIG_HOME/dotpkg/package.yaml` (or `~/.config/dotpkg/package.yaml`)
   after initialization
4. `packages.yaml` in the current directory for compatibility

When the initialized manifest is selected, the adjacent `state.yaml` is used
unless `--state-file PATH` is supplied. Legacy working-directory manifests
continue to use `$XDG_STATE_HOME/dotpkg/state.yaml` by default.

Use `clean --yes` only when removing stale managed packages is intended. If a
transaction is interrupted and a journal remains beside the state file, review
it and run `dotpkg recover --yes`.

See [DEVELOPMENT.md](DEVELOPMENT.md) for CLI usage, development commands,
Docker workflows, integration instructions, and release details.

## Installation

Releases provide libc-independent static binaries for `linux/amd64` and
`linux/arm64`. Download a pinned release and verify it before installing:

```sh
version=v0.14.1
curl --fail --location --remote-name \
  "https://github.com/lukelex/dotpkg/releases/download/${version}/dotpkg-linux-amd64"
curl --fail --location --remote-name \
  "https://github.com/lukelex/dotpkg/releases/download/${version}/SHA256SUMS"
sha256sum --ignore-missing --check SHA256SUMS
chmod 0755 dotpkg-linux-amd64
sudo install -m 0755 dotpkg-linux-amd64 /usr/local/bin/dotpkg
```

Use `dotpkg-linux-arm64` on ARM64 hosts. The binary does not include a package
manager or system tools: Arch operation requires `pacman` and normally `sudo`,
Debian/Ubuntu requires `apt`/`dpkg`, and Fedora/RHEL requires `dnf`/`rpm`.
Resource reconciliation additionally uses `id`, `getent`, and `systemctl`.
See [RELEASE.md](RELEASE.md) for release verification details.

### Optional self-update

Self-update is separate from `sync` and requires explicit configuration.
Add this to the base manifest, or to a host overlay (for example,
`hosts/myhostname.yaml` beside the selected manifest):

```yaml
self_update:
  package: dotpkg-bin
  origin: aur # or repo
```

For package-managed Arch executables, use `origin: repo` or `origin: aur` as
shown above. Run `dotpkg update` to use the exact system hostname's overlay if it exists;
otherwise it uses the base manifest. An existing overlay's `self_update` takes
precedence when present; an overlay without it uses the base setting. Select
an existing overlay with `--host NAME` (or `--host PATH`); a missing explicit
overlay is an error. Use `--manifest PATH` when needed. The command verifies
that the running binary belongs to the configured
package. It refreshes repository metadata for `repo` packages, checks for a
newer version, warns about Arch partial upgrades, and asks before upgrading
only that package. `--yes` skips confirmation; `--dry-run`/`--check` skips
metadata refresh and installation (cached repository metadata may be stale).
An AUR version lookup may still contact the AUR. `vercmp` must be installed;
`yay` is also required for AUR packages.

For standalone Linux amd64/arm64 binaries, configure this instead:

```yaml
self_update:
  origin: github
```

`dotpkg update` checks the latest stable release of `lukelex/dotpkg`, confirms
by default, downloads the matching binary and `SHA256SUMS`, verifies the
checksum, and atomically replaces the running executable. `--dry-run` only
checks release metadata; it does not download or replace the binary. The
executable's directory must be writable by the user running the command.
Package-managed executables cannot use `origin: github`. This opt-in updater
does not change the dotfiles integration's pinned-release requirement.
Older binaries (including v0.16.0) must be upgraded manually once to a release
that includes GitHub self-update before they can use this mode.

## Manifest and selections

The manifest keeps the dotfiles-compatible YAML shape. Packages may be grouped
under `common` and `profiles`, with optional selections and per-package
metadata:

```yaml
source: repo
common:
  packages:
    base:
      git:
      ripgrep:
profiles:
  desktop:
    packages:
      graphical:
        firefox:
          source: repo
        yay-tool:
          source: aur
    options:
      i3:
        default: false
        packages:
          i3:
```

Package metadata can declare `source: repo|aur|appimage|github`, group membership, config
links, and services. AppImage nodes use `source: appimage` with an HTTPS
`address`; their integrity metadata is resolved automatically. A host file supplied with `--host PATH` is deep-merged
over the manifest. Use `--manifest PATH` or `DOTPKG_MANIFEST=PATH` to select
the manifest; resource paths resolve relative to its directory unless
`--root PATH` is supplied.

GitHub artifacts install regular files from a pinned source archive or release
asset. Declare `files`, `directories`, or both. Dotpkg verifies the required
SHA-256 checksum and installs only below `$HOME`. It never runs repository
build scripts:

```yaml
hunk:
  source: github
  repo: lukelex/hunk
  ref: 0123456789abcdef0123456789abcdef01234567
  archive: source
  sha256: <64-character-sha256>
  files:
    - source: bin/hunk-pager
      target: $HOME/.local/bin/hunk-pager
    - source: bin/git-hunk
      target: $HOME/.local/bin/git-hunk
  directories:
    - source: share/hunk
      target: $HOME/.local/share/hunk
```

Sources are relative to the archive's single top-level directory. Each
directory mapping copies its contents recursively, preserving relative paths
and file permissions. For example, `share/hunk/delta.gitconfig` lands at
`$HOME/.local/share/hunk/delta.gitconfig`. A mapped directory must contain at
least one regular file. Targets within a package must be distinct and cannot
nest inside one another. Target paths must have no symlinked parents below
`$HOME`.

Dotpkg tracks each installed file separately. An upgrade removes obsolete
managed files, and a repeat sync repairs missing files. Local edits block
replacement or removal. Unrelated files and empty directories are left alone.

`archive: source` downloads `https://github.com/<repo>/archive/<ref>.tar.gz`.
Any other `archive` value is treated as a release-asset file name for the
pinned ref. Floating refs such as `main` and `latest`, archive path traversal,
symlinks, unsafe targets, and checksum mismatches are rejected. Installed files
and their content digests are tracked in state; `sync`, `clean`, and `recover`
remove only unmodified files owned by dotpkg.

## CLI and automation

The command set is:

```text
init       Create the per-user manifest and state files
validate   Validate manifest packages and backend availability
plan       Show package changes without applying them
diff       Read-only alias for plan
sync       Apply package changes and, optionally, resources
update     Upgrade this package-managed executable when explicitly enabled
clean      Remove stale managed packages and resources
recover    Roll back a pending package transaction
add        Declare, validate, install, and track one package
doctor     Produce read-only diagnostics
completion Generate Bash, Zsh, or Fish completion
version    Print the executable version
```

`dotpkg --version` and `dotpkg -v` also print the executable version;
`dotpkg --help` displays it alongside the command reference.

Use `--output json` with `plan`, `diff`, `sync`, or `clean` for a unified,
versioned plan document. For guided installation, use `dotpkg wizard`. Without
an existing manifest it offers a starter package setup for an installed Arch
Linux machine; custom manifests can define their own onboarding workflow.
See [guided installation](docs/onboarding.md).
Explicit package choices are accepted by `sync --selections PATH --require-selections`.
The plan schema is [plan-v1.json](schema/plan-v1.json) and
covers package, AppImage, GitHub artifact, remote-bundle, group, config,
executable-link, directory, and service actions. `doctor --output json`
provides a machine-readable diagnostic report.

Common operational flags include `--dry-run`/`--check`, `--yes`,
`--profile desktop|server`, `--resources`, `--replace`,
`--restart-services`, and `--timeout`. Commands prompt before changes by
default. `clean` never adopts or installs packages and removes only stale items
recorded as managed.

## Resources and safety

Resource reconciliation is opt-in with `--resources` and covers declared
Unix groups, configuration links, executable links, directories, systemd
services, and remote bundles. Resources can be declared independently or
attached to packages:

```yaml
resources:
  configs:
    - source: linux/config/my-tool
      target: $XDG_CONFIG_HOME/my-tool
      profiles: [desktop]
      selections: [i3]
  services:
    - name: my-tool.service
      scope: user
      profiles: [desktop]
      selections: [i3]
  executable_links:
    - source: linux/scripts
      target: /usr/local/bin
      prefix: u_
      prune: true
  directories:
    - $HOME/.ssh
    - $HOME/projects
    - $HOME/screenshots
    - $HOME/.local/share/applications
    - $HOME/backup_vim
```

Remote bundles copy only declared files or directories from a GitHub repository.
For example, the dotfiles manifest requests two skill directories and their license:

```yaml
resources:
  remote_bundles:
    - name: grill-me
      repository: mattpocock/skills
      paths: [skills/grill-me, skills/grilling, LICENSE]
      target: $HOME/.local/share/dotpkg/opencode-skills
      # commit: 4ae2317ddb22b046e26455e4f9c9b3aaaf62212d
```

`name` identifies the managed bundle. `repository` is a GitHub `owner/repo`;
`paths` is a nonempty list of repository-relative paths, each copied under its
basename in `target`. Paths must have distinct basenames and cannot overlap.
The destination must be under `$HOME/.local/share/dotpkg/`; it cannot overlap
another declared bundle. This resource copies files—it does not install
packages, run scripts, or validate application-specific formats.

Without `commit`, every `plan` or `sync --resources` queries the repository's
default branch for its current commit, even when the bundle is already
installed. An unreachable upstream fails the operation rather than reporting
"up to date." An optional 40-character `commit` uses that exact revision and
skips the update check. Both pinned and unpinned installations download the
archive only if the requested revision or installed content has changed.
Selected paths come from the same commit; HTTPS, timeouts, size limits, and
archive-path and symlink checks protect extraction. Downloaded content is
staged before the managed directory is swapped; a download, validation, or
state-write failure restores the previous installation. The installed commit
is recorded in state and old → new SHAs appear in text and JSON plans and in
doctor diagnostics. The local content digest detects changes after installation;
it is **not** an independently verified upstream checksum.

Dry-run does not write files. Existing user-owned destinations are never
adopted, even with `--replace`; `clean --resources` removes only stale, intact
bundles recorded as managed. Sync repairs tracked content drift; clean preserves
modified bundles and reports a conflict. Without `--resources` (including the dotfiles `--packages-only`
wrapper), package operations do not query or modify remote bundles.

An `executable_links` collection links executable files directly inside
`source` into `target`. `prefix` is optional and defaults to an empty string;
`prune: true` removes stale dangling symlinks matching the collection prefix.

Directory resources create user directories with mode `0755`. Existing
directories are adopted, and `clean` removes only empty directories previously
managed by dotpkg. Paths may use `$HOME`, `$XDG_CONFIG_HOME`, or a leading `~/`.

Config sources must remain inside the configured root, targets are restricted
to approved home/XDG locations, and broken or escaping symlinks are rejected.
Existing conflicting targets are preserved unless `--replace` is supplied.
System services use `sudo`; user services are tracked separately.

### Automatic service actions

Every `sync` detects changes to already-managed services' unit files,
unit-specific drop-in directories, and explicitly declared file/directory inputs.
It also detects packages changed by dotpkg when they declare the service in their
metadata or appear as an explicit dependency. Package versions changed by other
tools and transitive systemd/library dependencies are not inspected.

`--resources` is only needed to reconcile resource declarations: config links,
groups, directories, and service adoption/enablement. Service-change detection
and pending reload/restart offers also run during package-only syncs, including
runs with no package changes. Unmanaged services are not inspected or adopted
by those runs.

```yaml
resources:
  services:
    - name: tracker.service
      scope: user
      dependencies:
        - path: $XDG_CONFIG_HOME/tracker/config.yaml
          action: reload
        - path: scripts/tracker.sh
        - package: tracker
```

Paths may be absolute, root-relative, use environment variables, or start with
`~/`. Directories include their contents recursively, following symlinks with
cycle detection. Use the installed/linked path when the source and destination
can differ. Existing package service declarations remain valid; explicit service
objects can add dependencies to the same service.

The default action is restart; any restart dependency takes precedence over
reload dependencies. Unit and package changes always require restart, with a
systemd daemon-reload for changed units. An explicit reload failure stays pending
and never silently escalates to restart.

The first observation records a baseline without restarting existing services.
Subsequent runs detect content edits even when an existing symlink is unchanged.
After dependency-changing stages succeed, dotpkg lists affected services and
reasons and asks once for approval. `--yes` or `--restart-services` approves these
detected actions; the latter no longer forces restarts of unchanged services.
Unattended runs without either flag only report pending actions.

Declined and failed actions survive later runs in `service_tracking` state.
Reverting file contents to their applied baseline cancels those file reasons;
package reasons remain until handled. Inactive services stay stopped and clear
their pending actions. Newly enabled services do not receive redundant restarts.
Tracking is discarded when a service leaves management.

Dry-runs show actions without updating baselines. Unreadable dependencies produce
an error and preserve prior tracking. Service-action failures are reported after
attempting the other services, retain failed actions, and do not roll back
successful package changes.

AppImages are handled as a separate managed artifact stage rather than passed
to `pacman`, `apt`, or `dnf`. The node supplies an HTTPS `address`; a checksum
does not need to be written manually. GitHub release assets use their published
SHA256 digest, while other hosts must expose a `.sha256`/`.sha256sum` sidecar
or `.zsync` metadata. For hosts that resolve no digest automatically (for
example builds served behind a JSON-only update API), the node can pin one
directly with `sha256: <64-hex>`; the download is then verified against it.
Version-pinned addresses are required and `latest` is
rejected. The default target is `$HOME/.local/bin/<node-name>`; explicit
targets must stay inside the user home directory.

## State, recovery, and compatibility

The default state file is `$XDG_STATE_HOME/dotpkg/state.yaml`. It records
managed packages and origins, selections, profile, host, manifest identity, and
resource ownership. Writes are atomic. Older state files and the legacy sibling
`packages` file are migrated automatically; the previous YAML state is retained
as `state.yaml.bak`. Fields belonging to other dotfiles stages are preserved.

Package-changing operations create a journal beside the state file before
installing or removing packages. If an operation fails, dotpkg attempts
compensating installs/removals and restores state. If the journal remains after
an interruption, inspect it and run `dotpkg recover --yes`; recovery is best
effort and retains the journal when restoration itself fails.

## Backends and AUR behavior

The backend defaults to Arch and can be selected explicitly with
`DOTPKG_BACKEND=arch`, `debian`, or `fedora`. Debian/Ubuntu and Fedora/RHEL
support repository packages only; AUR packages are rejected on those backends.

Arch validation and installation use `pacman`, `yay`, and the AUR RPC. AUR
requests have configurable timeout and retry controls:
`--backend-timeout`, `--aur-retries`, `--aur-retry-delay`, and `--verbose`.
When `yay` is missing, dotpkg bootstraps `yay-git` from the AUR and checks out a
pinned source revision before building it; it never builds an unpinned moving
checkout.

## Dotfiles boundary

The [dotfiles repository](https://github.com/lukelex/dotfiles) consumes a
pinned, checksum-verified dotpkg release through its `linux/install/sync`
adapter. Its normal integration invokes package reconciliation plus the
optional group, config, and service stages; `--packages-only` is an adapter
option for stopping after packages. Other dotfiles responsibilities, such as
unrelated shell/configuration setup, remain outside dotpkg. The adapter pins a
release rather than downloading a moving `latest` binary.

## Development and limitations

Run the local checks with:

```sh
gofmt -w cmd internal
go test ./...
go vet ./...
git diff --check
```

Tests use fake command runners and mocked AUR HTTP; they never install or
remove packages and CI never uses live AUR access. dotpkg currently targets
Linux and the published binaries target only amd64 and arm64. See
[`DEVELOPMENT.md`](DEVELOPMENT.md) for Docker workflows, integration tests,
completion generation, and release procedures.
