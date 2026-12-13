# Preparing and publishing releases

dworm versions come from Git tags. There is no source-code version constant to
bump: local Makefile builds derive their version from `git describe`, and the
GitHub Actions release workflow injects the pushed tag into the host binary.

## Prepare

1. Choose a version. Use a minor release for new functionality; project environment
   configuration shipped in v0.5.0, self-update and embedded endpoints in v0.6.0,
   unattended-use features (daemon lock/state, `status --json`, exec socket) in v0.7.0;
   the background instance shared by all commands (CLI behaviour changes) is **v0.8.0**.
2. Update the README and add user-facing notes at `docs/releases/vX.Y.Z.md`.
   Include any host/endpoint compatibility or upgrade instructions.
3. Run the relevant checks:

   ```bash
   make test-race
   make build
   ./test/e2e/test-env-vars.sh
   ./test/e2e/test-project-env.sh
   ./test/e2e/test-devcontainer-env.sh
   ./test/e2e/test-instance.sh
   git diff --check
   ```

   Run the broader Docker suite when validating changes to forwarding or container
   lifecycle behavior. Conditional credential tests depend on host credentials
   and the appropriate tools inside the container.
4. Review the diff and commit the implementation, tests, and documentation.

Release preparation ends with the reviewed commit. Publication is triggered by
pushing its version tag.

## Publish

For the prepared v0.8.0 commit:

```bash
git tag -a v0.8.0 -m "v0.8.0"
git push origin HEAD
git push origin v0.8.0
```

Use the repository's configured signing settings when creating tags.
The [release workflow](../.github/workflows/release.yml) builds Linux and macOS
host binaries for amd64 and arm64. Before each host build, `make prepare-endpoints`
cross-compiles stripped, static Linux amd64 and arm64 endpoints. Both are embedded
in every host; archives contain only `dworm` and documentation/license files.
The archive layout remains `dworm_<tag>_<os>_<arch>/dworm`, with SHA-256 entries
for each archive in `checksums.txt`.
The workflow uploads platform archives and checksums, and creates a GitHub release
using the version's prepared notes plus generated commit notes. Tags without a
matching notes file retain generated release notes.

After the workflow succeeds, inspect the release assets and verify that the
downloaded host reports the expected version with `dworm --version`.

The first embedded-endpoint release must be installed using the installer or
manually. Subsequent stable releases can be installed with `dworm self-update`.
It uses go-selfupdate v1.5.2 with a mandatory `checksums.txt` validator for both
discovery and installation. Source review of that version confirms replacement
uses mode 0755 and same-directory rename, with rollback attempted on final rename
failure. dworm resolves symlinks before calling it and reports rollback failures.
Linux fixture tests exercise actual replacement; macOS cross-builds alone are
not macOS runtime replacement validation.

## v0.5.0 validation record

- `make test-race` and `make build` passed during implementation.
- Release-preparation cross-builds passed for macOS amd64/arm64 and Linux arm64,
  completing the host platform matrix alongside the native Linux amd64 build.
- Independent Bash-session tests passed, including refreshed values, restored
  defaults, literal quoting, preserved prompt hooks, and pinned overrides.
- `test-env-vars.sh` and the isolated `test-project-env.sh` passed with Docker.
- The broader Docker suite was not fully successful: the SSH test queried plain
  `docker exec` instead of the environment-aware launcher; the GPG test failed
  while attempting to install missing container tools; the run timed out during
   rebuild. This is not a claim that the full E2E suite passed.

## v0.6.0 validation record

- Go unit/race tests and `go vet ./...` passed. HTTP fixtures cover all four host
  asset names, nested extraction, stable selection, current/newer versions,
  checksum absence/mismatch, network/platform errors, directory permissions,
  symlink preservation, and execution of the installed fixture.
- Embedded payload tests inspect ELF machine types for both architectures;
  injection tests verify image-ID inspection and temporary cleanup on success,
  copy failure, and publish failure.
- Linux amd64 native builds and Linux arm64/macOS amd64/macOS arm64 cross-builds
  passed. No macOS runtime replacement or ARM64 container execution was tested;
  this runner has no ARM64 emulation registered.
- `python3 test/install_test.py` passed for single-binary and legacy two-binary
  archives, including preserving old endpoints for new installations.
- The isolated `test-embedded-endpoint.sh` passed with only a copied host binary:
  synthetic git credentials and port forwarding work after atomic replacement of
  the executing endpoint file. This tests replacement continuity with the same
  payload, not an end-to-end upgrade between two published endpoint revisions.
- The broader Docker suite passed port forwarding, environment variables,
  project environment refresh, and rebuild. SSH failed its existing plain
  `docker exec` environment assertion; GPG failed installing missing tools;
  removal hit an image referenced by multiple tags; real git credentials skipped
  because no host helper was configured. The full suite is not claimed to pass.

## v0.7.0 validation record

- `go test ./...` and `go vet ./...` passed on Linux amd64 (Go 1.27.1); the exec,
  instance-lock, and status suites also passed 10 repeated runs. The race detector
  was not run: the validation host has no C compiler for cgo.
- Host cross-builds passed for Linux arm64 and macOS amd64/arm64. macOS was not
  runtime-tested; its exec socket lacks `SO_PEERCRED` and raw-mode hangup detection.
- The full Docker suite passed 9 tests (port forwarding, environment variables,
  exec stdio both via the socket and `docker exec`, exec socket, daemon lifecycle,
  project environment, embedded endpoint, rebuild, remove). SSH, GPG, and git
  credential tests skipped: no agent, secret keys, or credential helper on the host.
- A throwaway systemd user unit (`systemd-run --user`, `Restart=on-failure`)
  reconnected after `docker restart` (one restart), stopped as `inactive (dead)`
  with exit status 0 while the container kept running, and logged no carriage
  returns to journald.

## v0.8.0 validation record

- `go test ./...` and `go vet ./...` passed on Linux amd64 (Go 1.27.1). `make test-race` passed
  5 repeated runs (10 for `internal/host`), with `GORACE=log_path=…` also collecting reports from
  the fake instances the `ensure` tests spawn: none. Host cross-builds passed for Linux arm64 and
  macOS amd64/arm64; macOS was not runtime-tested.
- The full Docker suite also passed with a race-enabled `bin/dworm` (`go build -race`, endpoint
  unchanged) and `GORACE=log_path=…` inherited by every dworm process, including detached
  instances; no reports. The TUI reconnect scenario below was repeated with that binary.
- Unit tests run the instance against fake container/endpoint dependencies (socket before ready,
  state sequence, stop, failure, reconnect with exit 255/`bridge lost`, refused tunnels,
  `container_stopped`), concurrent `ensure` calls against the test binary re-executed as a
  detached fake instance (one instance, all clients succeed), version mismatch, the event bus
  (snapshot, history, drop markers), and TTY execs on real PTYs (resize, Ctrl-C, SIGHUP-first
  hangup of the whole session).
- The full Docker suite passed 10 tests (port forwarding, environment variables, exec stdio via the
  instance and `--no-bridge`, exec socket, foreground lifecycle with reconnect after
  `docker restart`, the instance test, project environment, embedded endpoint, rebuild, remove).
  SSH, GPG, and git credential tests skipped: no agent, secret keys, or credential helper on the
  host.
- Manually: the TUI (`dworm shell` on a PTY) showed `[reconnecting...]` during `docker restart`
  and started a new working shell afterwards.

## v0.8.1 validation record

- `go test ./...`, `go vet ./...`, and `make test-race` passed on Linux amd64; `make build` passed.
- Unit tests cover the Compose removal plan and docker calls with a fake `docker` (all services,
  image order and dedup by tag, networks, volumes kept or removed, failures collected, the
  single-container path), the published state switching to `reconnecting` as soon as execs are
  refused, `dworm exec` waiting for a reconnect (one attempt reaches the endpoint), giving up after
  `--timeout`, never re-sending a started command, and the exit code mapping.
- Docker: `test-remove.sh`, the new `test-remove-compose.sh` (app with `-uid` image, sidecar
  service, named volume; pulled image and volume kept, volume removed with `--volumes`),
  `test-daemon.sh` (now runs `dworm exec` immediately after `docker restart`; it failed with
  `not ready` on a v0.8.0 build), `test-instance.sh` (`exec --no-start` after `down` exits 125),
  `test-exec-stdio.sh`, and `test-exec-socket.sh` passed. The full Docker suite was not run.

## v0.9.0 validation record

- `make test-race`, `go vet ./...`, `make build`, and `git diff --check` passed on
  Linux amd64 (Go 1.27.2).
- Config and fake-CLI tests cover validation, inherited/configured precedence,
  literal and empty values, custom config paths, startup and rebuild, and
  isolation from the parent process, other Docker commands and `.dworm.env`.
- The new isolated `test-devcontainer-env.sh` passed with Docker Compose v5.6.0,
  Buildx v0.38.0 and Dev Container CLI 0.89.0: fresh Compose build and rebuild
  work without a command prefix, the configured variables reach the host CLI
  and Compose, and they do not appear in container sessions.
- `test-env-vars.sh`, `test-project-env.sh`, and `test-rebuild.sh` passed.
  `test-instance.sh` initially failed its SIGKILLed TTY client cleanup assertion;
  after recreating the test container via `test-rebuild.sh`, it passed in full.
  The full Docker suite was not run.

## v0.9.1 validation record

- `make test-race`, `make build`, and `git diff --check` passed on Linux amd64.
- A unit test checks the yamux configuration: keepalive enabled, ping/write and
  stream-open timeouts set to `BridgeStallTimeout` (5 min), and the config accepted
  by `yamux.VerifyConfig`. The host stalls themselves (about three minutes, under
  memory pressure) were diagnosed from instance logs and were not reproduced.
- `TestTTYClientsOverInstanceSocket` (`internal/endpoint`) fails intermittently
  (about 1 in 5 runs) with and without this change: a status bar redraw lands
  inside the expected output. It is not related to the release.

## v0.9.2 validation record

- `make test-race`, `go vet ./...`, `make build`, and `git diff --check` passed on
  Linux amd64 (Go 1.27.2). `TestTTYClientsOverInstanceSocket` passed 10 of 10 race
  runs after its scripts print each size line in one write (the documented flake).
- TUI unit tests replay dworm's output into a second `x/vt` emulator standing in
  for the host terminal (shell screen restored after modes 47/1047/1049, saved
  cursor and attributes kept across status bar redraws, row and region clamping).
  A randomized test checks that batched and skipping shadow feeding leaves the
  emulator exactly as plain feeding does; `FuzzWritePTYOutput` ran for two minutes
  (about 64k inputs) without failures.
- In tmux (80×24) against this repository's devcontainer: after a curses
  application, the shell lines and the prompt were back and the session stayed on
  the TUI's screen (v0.9.1: host screen, cursor in row 0); after `top`, the prompt
  was on the last shell row and the status bar intact (v0.9.1: prompt on the
  status bar row).
- 50 MB output flood through `dworm shell` on a PTY (200×60): 2.5 s plain and
  2.6 s colored (v0.9.1 renderer: 1.8 s and 5.4 s).
- Docker: `test-env-vars.sh`, `test-project-env.sh`, `test-devcontainer-env.sh`,
  and `test-instance.sh` passed. The full Docker suite was not run; real terminal
  emulators other than tmux were not tested.

## v0.9.3 validation record

- `make test-race`, `make build`, and `git diff --check` passed on Linux amd64.
- The injection unit test (fake `docker`) checks that staging cleanup and the
  publish step (`chown 0:0`, `chmod 0755`, atomic `mv`) run with `-u 0`, and that
  only the endpoint start runs as the container's default user.
- Reproduced and fixed on a Compose devcontainer with remote user `vscode`
  (UID 1001, `updateRemoteUserUID: false`) on a host user with UID 1000: v0.9.2
  failed at `chmod`; with the fix the endpoint started (`root:root 0755` binary,
  process running as `vscode`) and `dworm exec -- id` reported UID 1001. A
  throwaway `ubuntu:24.04` devcontainer with a matching UID (1000) still worked,
  including re-injection over the root-owned binary after the endpoint was killed
  (one reconnect).
- Docker: `test-embedded-endpoint.sh` (now also checks owner, mode and the
  endpoint's non-root user; its live replacement runs as root), `test-instance.sh`,
  `test-env-vars.sh`, `test-project-env.sh`, `test-devcontainer-env.sh`,
  `test-exec-stdio.sh`, and `test-daemon.sh` passed. The full Docker suite was not
  run.
