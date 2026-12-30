# Build pipelines

How each artifact is produced. Orchestration entry: [`../../Makefile`](../../Makefile).
Release pipeline definition: [`../../.goreleaser.yml`](../../.goreleaser.yml).

## Producers and outputs

| Artifact | Producer | Inputs | Output | Trigger |
|---|---|---|---|---|
| Go binary `graywolf` | `make graywolf` (= `release web` + `go build`) | `cmd/graywolf/`, `pkg/...`, `web/dist/` (embedded) | `bin/graywolf` (+ `bin/graywolf-modem` copied from `target/release/`) | Manual |
| Go binary + web only (skip Rust) | `make graywolf-quick` (= `web` + `go build`) | same as above, minus `target/release/graywolf-modem` | `bin/graywolf` only; reuses existing `bin/graywolf-modem` | Manual; safe when `proto/` + `VERSION` unchanged |
| Rust modem (native dev) | `make release` | `graywolf-modem/`, `proto/graywolf.proto`, `VERSION` | `target/release/graywolf-modem` (workspace root, not `graywolf-modem/target/`) | Manual; see [invariant 1](invariants.md) |
| Rust modem (cross arm64) | `cross` per [`../../Cross.toml`](../../Cross.toml) | same + Docker image with aarch64 ALSA/udev libs and protoc | `target/<triple>/release/graywolf-modem` | Release CI |
| Rust modem (cross armv6) | `cross` per [`../../Cross.toml`](../../Cross.toml) target `arm-unknown-linux-gnueabihf` | same + Docker image with armhf ALSA/udev libs and protoc | `target/arm-unknown-linux-gnueabihf/release/graywolf-modem` | Release CI; scalar VFP, no NEON -- covers ARMv6-only Pi 1, Pi Zero / Zero W (and runs on any ARMv7 board too) |
| Rust modem (cross armv7+NEON) | `cross` per [`../../Cross.toml`](../../Cross.toml) target `armv7-unknown-linux-gnueabihf` | same Docker image / `:armhf` libs as armv6 (shared `arm-linux-gnueabihf` multi-arch tuple) | `target/armv7-unknown-linux-gnueabihf/release/graywolf-modem` | Release CI; NEON enabled via [`../../.cargo/config.toml`](../../.cargo/config.toml) so the AFSK demod FIR loop vectorizes -- for Cortex-A7+ boards (e.g. RV1106). Will SIGILL on ARMv6-only Pi |
| Web UI | `make web` (`npm install`, `npm run build`) | `web/src/`, `package.json`, themes, public, generated TS client | `web/dist/` (gitignored, then `go:embed` -- [invariant 12](invariants.md)) | Triggered by `make graywolf` / `make all` / `make api-client`. On Android, the `webBuild` Gradle task in `android/app/build.gradle.kts` also produces `web/dist/` before `goCrossCompile` runs, so APK builds can never ship a stale SPA. |
| Android APK / AAB | `./gradlew :app:assembleDebug` (APK) / `:app:bundleRelease` (Play AAB), run from `android/` | `android/`, `web/dist/` (auto-built via `webBuild`), Rust cdylib via `cargoNdkBuild`, Go binary cross-compiled per ABI via `goCrossCompile_{arm64-v8a,x86_64}` | `android/app/build/outputs/{apk,bundle}/...` | Manual; CI workflow planned in [`../superpowers/plans/2026-05-21-android-play-store-pipeline.md`](../superpowers/plans/2026-05-21-android-play-store-pipeline.md). Release signing reads keystore from `GRAYWOLF_KEYSTORE_*` env vars; emits an unsigned APK if env is absent. `versionCode` / `versionName` derive from the repo-root `VERSION` file at configure time, so `make bump-*` cascades into Android automatically. |
| TS API client | `make api-client` (`make docs` + `npm run api:generate`) | `pkg/webapi/docs/gen/swagger.{json,yaml}` | `web/src/api/generated/api.d.ts` (committed) | `make bump-*`; CI guard `api-client-check` |
| Proto codegen (Go) | `make proto` (`protoc --go_out`) | [`../../proto/graywolf.proto`](../../proto/graywolf.proto) | `pkg/ipcproto/graywolf.pb.go` (committed) | Manual after proto edits |
| Proto codegen (Rust) | `prost-build` in [`../../graywolf-modem/build.rs`](../../graywolf-modem/build.rs) | `proto/graywolf.proto`, `VERSION` | `OUT_DIR/graywolf.rs` (build-tree only; included via `src/ipc/proto.rs`) | Every `cargo build` (cargo `rerun-if-changed`) |
| Swagger spec | `make docs` (`swag init` + `tagify`) | swag annotations in `pkg/webapi`, `pkg/modembridge`, `pkg/webauth` | `pkg/webapi/docs/gen/swagger.{json,yaml}` (committed) | `make bump-*`; CI guard `docs-check` |
| Handbook OpenAPI sibling | `make docs-api-html` | `gen/swagger.{json,yaml}` | copies them to `docs/handbook/openapi.{json,yaml}` | Manual; see "two copies" note below |
| Published handbook (chrissnell.com/software/graywolf/) | `make handbook-sync` (rsync to a locally mounted NFS share) or `make handbook-sync-ssh` (rsync over SSH, `HANDBOOK_SSH_DEST`) | `docs/handbook/` as committed (static HTML, no build step) | maintainer's Synology static-site share | Manual, maintainer-only (private LAN host); not part of CI or `make bump-*`, so the live site lags `main` until someone syncs |
| In-app release notes | hand-edited [`../../pkg/releasenotes/notes.yaml`](../../pkg/releasenotes/notes.yaml) | n/a | embedded in Go binary via `go:embed` | Hand-authored; bump targets refuse without an entry for the new version (see project [`../../CLAUDE.md`](../../CLAUDE.md)) |
| Release commit + tag | `make bump-point` / `make bump-minor` / `make bump-beta` | All of the above | git commit + `git tag vX.Y.Z` + push | Manual |
| Goreleaser archives | `.goreleaser.yml` `archives:` | Go binary (built per OS/arch by goreleaser) + `rust-bin/<os>_<arch>/graywolf-modem*` (pre-built outside goreleaser, supplied as `extra_files`) | Tarball / zip in goreleaser dist | Tag push (`release.yml`) |
| `.deb`, `.rpm` | goreleaser `nfpms:` | Go binary + rust-bin + systemd unit + udev rules + post/pre scripts | `.deb` / `.rpm` artifacts | Tag push |
| 406 MHz decoder | [`../../packaging/fetch-dec406.sh`](../../packaging/fetch-dec406.sh) | `dec406_scan` release archives of `moricef/dec406`, version and SHA-256 pinned in the script | `dec406-bin/<os>_<arch>/`, bundled by the archives, `.deb`/`.rpm` and NSIS (`DEC406_DIR`); a note replaces it for armv6, Windows x86 and macOS; not in the OCI image | Run before goreleaser and makensis |
| OCI image | goreleaser `dockers:` + [`../../Dockerfile.goreleaser`](../../Dockerfile.goreleaser), [`../../Dockerfile.goreleaser.arm64`](../../Dockerfile.goreleaser.arm64) | Go binary + `graywolf-modem-{amd64,arm64}` | On this fork: `ghcr.io/moricef/graywolf:<tag>-{amd64,arm64}`, manifest list `:<tag>` and `:latest` | Versioned `v*` tag push |
| Arch AUR | [`../../packaging/aur/PKGBUILD`](../../packaging/aur/PKGBUILD) (pkgname `graywolf-aprs`) | github archive of the tag, `.service`, `.sysusers` | AUR (off-repo upload by maintainer) | `make bump-*` rewrites `pkgver` in `PKGBUILD` and `.SRCINFO` |
| Windows NSIS installer | [`../../packaging/nsis/graywolf.nsi`](../../packaging/nsis/graywolf.nsi) (`makensis`) | `BINARY_PATH`, `MODEM_PATH`, `APP_VERSION`, `APP_VERSION_NUMERIC` | `graywolf_<ver>_Windows_x86_64.exe` | Manual; outside goreleaser |
| Pre-built rust-bin (CI) | rust-build matrix in `.github/workflows/release.yml` | Per-target `cargo build --release` (Linux amd64, arm64, armv6, armv7; macOS amd64, arm64; Windows amd64) | `rust-bin/<os>_<arch>/graywolf-modem[.exe]` -- note the two 32-bit ARM modems land in distinct dirs `linux_arm` (armv6) and `linux_armv7` (NEON); plus top-level `graywolf-modem-{amd64,arm64}` for the docker context (no 32-bit ARM docker image) | Tag push |

## CI workflows

| Workflow | Triggers | Jobs |
|---|---|---|
| `ci.yml` | push to main, PRs to main | Go vet + test (runs `docs-check` and `api-client-check` via `make go-test`) |
| `release.yml` | tag push `v*` | Rust build matrix, then goreleaser orchestrates Go + nfpm + docker |
| `fuzz.yml` | nightly `0 8 * * *` UTC, manual | `go-fuzz` on `pkg/ax25` and `pkg/aprs` |

The pre-commit hook in [`../../.githooks/`](../../.githooks/) (wired via
`make install-hooks`) runs the same `docs-check` / `api-client-check`
guards locally.

## RXT fork test builds

RXT builds from `moricef/graywolf` are GitHub pre-releases identified by the
exact packaged commit. Their tag is `rxt-<sha8>` and their title is
`Graywolf RXT test build <sha8>`. They retain the current base version in the
package filenames and do not use a `make bump-*` target or add an in-app
versioned release note.

Run `release.yml` with `workflow_dispatch` on the RXT branch, confirm its
`headSha`, wait for all jobs to pass (the macOS one may be missing, see below), download `snapshot-packages`, and verify
`sha256sum -c checksums.txt`. Only then tag that same commit and attach those
verified artifacts to a GitHub pre-release. An `rxt-*` tag intentionally does
not trigger `release.yml`: the workflow's publication trigger is limited to
`v*` tags.

RXT test builds do not publish OCI images and do not move the GHCR `latest`
tag. Full operational rules and the required user approval checkpoint are in
[`../../AGENTS.md`](../../AGENTS.md).

## Rust modem uses the pure-Rust HID backend (no system libhidapi/libudev)

### Linux amd64 runtime baseline

The native Rust Linux amd64 job is pinned to `ubuntu-22.04`, whose glibc
baseline is 2.35. Do not use `ubuntu-latest` for this native link step:
the October 2026 Ubuntu 26.04 runner produced `log10f`/`atan2f` references to
`GLIBC_2.43`, preventing the resulting modem from starting on Debian 13
(glibc 2.41). The unpublished `3b302bfe` snapshot exposed this during local
artifact verification. Cross-compiled ARM jobs retain their container sysroots.

Rust cache keys include the selected runner label to avoid reusing native
objects across runner baselines. Before uploading the Linux amd64 modem,
`release.yml` checks all required GLIBC versions are at most 2.35 and runs
`--version`, requiring the expected version and commit. Changing this baseline
requires reviewing supported Linux distributions and validating real artifacts.

### macOS build host and target architectures

One `macos-15` job, on the hosted ARM64 runner, builds both macOS modems. Apple Silicon
builds for `aarch64-apple-darwin`; the amd64 binary cross-compiles for
`x86_64-apple-darwin` with the same Apple SDK and Clang. Either runner type can
be out of capacity: ARM runners were on October 28, 2026, and `macos-15-intel`
runners repeatedly were from December 26 to 29, so the label may have to change
again. Both targets build on either type, and one job means one runner to wait for.

A `workflow_dispatch` build goes on without the macOS packages when no runner is
assigned (GitHub gives up after about 15 minutes); re-running the failed job later
builds them. A `v*` release still requires every target.

A pre-build guard verifies the ARM64 host and resolves `SDKROOT` through
`xcrun`. A post-build `lipo -archs` guard verifies the actual Mach-O binary is
exactly x86_64 or arm64 as requested. Intel binaries are not runtime-tested on
the ARM host. Cache keys include both the Rust target and runner label.
Rust documents this cross-compilation path in
https://doc.rust-lang.org/rustc/platform-support/apple-darwin.html.

The CM108 HID PTT path depends on `hidapi`, but
[`../../graywolf-modem/Cargo.toml`](../../graywolf-modem/Cargo.toml) pins it
with `default-features = false, features = ["linux-native-basic-udev"]` on
non-Android targets. That selects hidapi's **pure-Rust hidraw backend** plus
the pure-Rust `basic-udev` enumeration crate:

- **No system `libhidapi`** is compiled or linked on Linux -- the C backend
  (which emits `hid_init` / `hid_enumerate` / `hid_free_enumeration` and needs
  `-lhidapi` at link time) is never selected. `cargo tree -e features -i hidapi`
  should show only the `linux-native-basic-udev` feature.
- **No `libudev`** build/runtime dependency (device discovery walks
  `/sys/class/hidraw/` directly). Deliberately avoid the plain `linux-native`
  feature -- it pulls the libudev-FFI `udev` crate and re-triggers the cross-rs
  armv6 link failure.
- macOS (IOKit) and Windows (SetupAPI) backends are `cfg(target_os = ...)`
  gated and unaffected.

Historical context: GH [#512](https://github.com/chrissnell/graywolf/issues/512)
reported `undefined symbol: hid_enumerate` building on CachyOS/Arch. That was an
**old release (0.10.1)** that predated this backend selection and linked the C
backend without system libhidapi present. The pure-Rust backend landed in
`cbfa1c4b` (first shipped in v0.13.13); any release from v0.13.13 on links no
C hidapi and needs no `hidapi` system package. To verify a fresh build:
`readelf -d target/release/graywolf-modem | grep -i hidapi` prints nothing and
`nm -D` shows no undefined `hid_*` symbols.

## Two 32-bit ARM builds share one dpkg arch

There are two distinct 32-bit ARM hard-float builds, and both the Go
(`GOARM=6`/`GOARM=7`) and Rust (`arm-` / `armv7-unknown-linux-gnueabihf`)
sides build twice:

- **armv6** (`GOARM=6`, scalar): broad compatibility, runs on every 32-bit
  Pi including ARMv6-only Pi 1 / Pi Zero.
- **armv7+NEON** (`GOARM=7`): NEON enabled in
  [`../../.cargo/config.toml`](../../.cargo/config.toml) so the demod FIR
  loop vectorizes. For Cortex-A7+ boards; **SIGILLs on ARMv6-only Pi**.

The trap: Go reports both as `goarch=arm` and dpkg labels both `armhf`, so
naive config makes the two collide (same archive name, same
`graywolf_<ver>_armhf.deb`, and the wrong Rust modem gets bundled). The
`.goreleaser.yml` disambiguates **by `GOARM`** in three places — archive
`name_template` (`armv6l` vs `armv7l`), the Rust modem `src` paths
(`rust-bin/linux_arm` vs `rust-bin/linux_armv7`), and the nfpm
`file_name_template` (armv7 gets an explicit `_armv7l` name; everything
else keeps `ConventionalFileName`). If you add another `goarm` value,
update all three or artifacts will silently overwrite each other.

## OpenAPI lives in two places

The swag-generated spec is committed to
`pkg/webapi/docs/gen/swagger.{json,yaml}` and is the source of
truth for the TS client generator. `make docs-api-html` copies it next to
the hand-edited [`../handbook/api.html`](../handbook/api.html), producing
[`../handbook/openapi.json`](../handbook/openapi.json) and
[`../handbook/openapi.yaml`](../handbook/openapi.yaml). The two copies
should agree because the handbook one is `cp`'d from the gen one. CI's
`docs-check` enforces that the gen file matches `make docs` output.

## Hand-edited (NOT pipelined)

- `docs/handbook/*.html` -- operator handbook, hand-edited. Only the
  `openapi.{json,yaml}` siblings are regenerated by `make docs-api-html`;
  `api.html` itself is checked-in static HTML and is not regenerated.
- `notes.yaml` release notes -- hand-authored before bump.
- [`../../packaging/nsis/graywolf.nsi`](../../packaging/nsis/graywolf.nsi)
  invocation -- run by hand, not goreleaser.
- `docs/changelogs/`, `docs/superpowers/` -- manual.

## Release ritual (summary)

The full operator-facing release flow lives in [`../../CLAUDE.md`](../../CLAUDE.md).
Wiki-side notes:

1. A `notes.yaml` entry for the new version must exist before
   `make bump-*`; the targets `grep` for it and refuse otherwise.
2. The bump target rewrites `VERSION`, `graywolf-modem/Cargo.toml`,
   `Cargo.lock`, `packaging/aur/PKGBUILD`, `packaging/aur/.SRCINFO`, and
   the sample tag in `docs/handbook/installation.html`. See
   [invariant 3](invariants.md).
3. Retag contract: if CI fails after the tag is pushed, delete and
   re-tag the same version; do not rewrite the release note. See
   [invariant 5](invariants.md).

For the `moricef/graywolf` RXT fork, invoke a bump with
`GIT_REMOTE=moricef RELEASE_REPO=moricef/graywolf`. `GIT_REMOTE` selects the
push destination; `RELEASE_REPO` selects the AUR source URL in both `PKGBUILD`
and `.SRCINFO`. This branch's GoReleaser configuration publishes OCI images
under `ghcr.io/moricef/graywolf` and uses the fork as the package homepage.
The Android signing and Play upload job runs only in `chrissnell/graywolf`;
the fork's tag still builds the Android debug variant but does not publish a
signed Android release.

## Local feature validation

The local operator workflow in `AGENTS.md` requires installing completed,
checked features for testing. Build the web UI and Go binary with
`make graywolf-quick` when Rust, proto and VERSION are unchanged. Preserve the
existing systemd configuration and database, retain a bounded rollback copy,
replace the binary while the service is stopped, then restart and verify the
HTTP UI and service logs. Local installation does not authorize publication.

## Manual Windows x86 (32-bit) package

`scripts/build-windows-386.sh [output-dir]` cross-builds the SPA and Go
application with `GOOS=windows GOARCH=386 CGO_ENABLED=0`, plus the Rust modem
with `i686-pc-windows-gnu`, then produces a portable x86 ZIP and checksum file.
It does not publish or change VERSION. The normal
NSIS installer remains x64. Snapshot archives now include Windows x86 too.
Both binaries in the manual ZIP are
checked as PE32/i386; GNU runtime linkage is static (`+crt-static`).

Linux build prerequisites: Go, Node/npm, Rust with the
`i686-pc-windows-gnu` target, and `gcc-mingw-w64-i686-win32` (which supplies
the compiler and binutils). `modernc.org/sqlite` v1.31.0 adds the missing
Windows/386 backend; keep its required libc v1.55.3 and accompanying Go module
updates together. The previous SQLite v1.23.1 cannot compile on Windows/386.
No GORM driver switch or CGO dependency is needed for Go.

`scripts/windows/smoke-windows-386.ps1 -PackageDir <folder> [-Port 18080]
[-KeepRunning]` checks the PE headers, both version commands, optional
`configstore.test.exe`, a fresh isolated database, HTTP and Rust IPC startup.
The test touches only `smoke-state/` beside the supplied package and stops
only its own process tree unless `-KeepRunning` is set.

Validated on 13 November 2026 in Windows 11 VirtualBox/WOW64: x86 configstore
migration/persistence tests pass; Web UI HTTP 200; modem RUNNING; versions
match. This does not replace validation on an actual Windows 10 x86 system.
Operator instructions: [`../handbook/installation.html#windows-x86`](../handbook/installation.html#windows-x86).

### Windows x86 snapshot packaging and runtime gate

`release.yml` builds the 32-bit modem natively on `windows-latest` with
`i686-pc-windows-msvc` and static CRT linkage, separately from the existing
x64 modem. GoReleaser adds only Windows/386 (Linux/Darwin 386 are excluded),
uses `rust-bin/windows_386`, and names the archive `windows_x86.zip`.
Manual Linux builds continue to use GNU MinGW; these are distinct toolchains.

On workflow_dispatch, `windows-x86-smoke` downloads the snapshot ZIP, checks
both PE32 headers and exact commit/version stamps, runs Windows/386 configstore
migration tests and tests a fresh app database, HTTP UI and Rust IPC startup
with `scripts/windows/smoke-windows-386.ps1`. A failed check fails the workflow;
`windows-386-smoke-results` retains the evidence. Snapshot assets must still
pass the ordinary checksum verification and release approval procedure.
