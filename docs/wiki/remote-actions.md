# Remote Actions and authenticated iGate control

Operator-curated affordance that turns the same `@@<otp>#<action>` wire
grammar into outbound traffic: the operator picks a remote station in
Messages, fires a saved macro (or types a free-form action), and the
Messages send path delivers `@@<otp>#<action> [k=v ...]` to that
station. The remote side runs the inbound [Actions
subsystem](actions.md); this side just composes and sends.

Lives in [`../../pkg/remoteactions/`](../../pkg/remoteactions/) with
persistence in [`../../pkg/configstore/`](../../pkg/configstore/) and
wiring in [`../../pkg/app/wiring.go`](../../pkg/app/wiring.go). REST
handlers under
[`../../pkg/webapi/remote_actions_*.go`](../../pkg/webapi/). UI lives
under `web/src/components/messages/remote_actions/`.

## Sibling, not fork

`pkg/remoteactions/` is a **sibling** of `pkg/actions/`, not a fork.
The two share **only the wire grammar** — `pkg/actions/parser.go`
exports `ValidActionName` and `MaxActionNameLen`, which
`pkg/remoteactions/validate.go` consumes so outbound macro creation
rejects names the receiver would refuse. There is no runtime coupling:
- Inbound classifier never reads remote credentials or macros.
- Outbound macro fires never enter the inbound classifier.

## Wire grammar (recap)

```
@@<otp>#<action> [k=v ...]
```

Same grammar as inbound. `<otp>` is six digits or empty when the
remote Action has `otp_required=false`. The outbound side does not
know the remote Action's `otp_required` value, so the operator picks
"manual OTP" (omit) vs. "use credential" (six digits stamped from a
TOTP secret) per macro.

## Hot path

```
operator clicks macro tile
  -> pkg/remoteactions store loads macro + (optional) credential
  -> POST /api/remote-actions/otp/{credId} -> RFC 6238 TOTP code
  -> frontend assembles "@@<digits>#<name> [args]"
  -> POST /api/messages (existing send path; identical to typed lines)
  -> pkg/messages.Service.SendMessage -> RF/IS as configured
```

The macro fire is **indistinguishable on the wire from a hand-typed
line**. There is no `Source: macro` flag in the messages table; the
auditor sees one outbound message of kind `text`.

## CA2RXU authenticated control

Operator setup and the distinction between ordinary queries and signed setting
changes are documented in [Send an authenticated iGate command](../handbook/remote-actions.html#ca2rxu-control).
For first-time setup, the illustrated walkthrough ([English](../handbook/authenticated-control-en.html),
[French](../handbook/authenticated-control-fr.html)) provides screenshots and a
printable PDF using one controller/target example.
The sender resolves its controller identity from Graywolf's Station Callsign
(`pkg/webapi/messages.go::resolveOurCall`); the iGate checks that exact source
against `remoteManagement.authController`. The published iGate firmware verifies
the signed target using `Config.callsign` (Station's Callsign-SSID), even when
the RF message is addressed to its tactical callsign. Graywolf keeps `TargetCall`
as the conversation/RF recipient and credential lookup key, while `SignedTarget`
(`signed_target` in REST/SQLite) is the iGate Station Callsign-SSID used in the
HMAC. Address the conversation to the name displayed on air and enter the
iGate Callsign-SSID as the signed identity in Install key or Key settings.
For example, address `BURNTX` while signing with `N7UV`. No firmware update is
needed: deployed firmware retains verification against `Config.callsign`.
The legacy managers list still gates
`?TX=?` and `?EM=?` queries, independently of the signed-command controller.

The same drawer also contains a separate controller for CA2RXU iGates using
the `!RC1` protocol. It is deliberately independent from the `@@`/TOTP macro
system: CA2RXU commands use HMAC-SHA-256 over the controller, target, key ID,
persistent counter and exact command. The six shortcuts are `EM=ON`,
`EM=OFF`, `TX=ON`, `TX=OFF`, `COMMIT` and `RESTART`; the free-form
"Authenticated command" field ("Send signed command") uses the same endpoint,
key, signed identity and persistent counter. Use it for `RXT=?`, `RXT=ON`,
`RXT=OFF` and `OTA=...`. Text typed in the conversation's message box is sent
unsigned: an iGate ignores `RXT=?` sent that way.
There is no command allowlist in Graywolf: firmware decides which commands it
supports. Commands are trimmed and uppercased, start with an ASCII letter,
and contain printable ASCII without spaces, colon, braces, pipe or tilde.
The maximum is 41 command bytes, reduced by the actual counter length so the
complete `!RC1:A:<base36-counter>:<command>:<tag>` body stays within 67 bytes.
Envelope validation runs inside the reservation transaction; rejected input
rolls back the counter, while an ambiguous transport failure still consumes it.
Never prepend `@@#`: that belongs to the separate Actions mechanism.
OTA examples are `OTA=?`, `OTA=PROFILE,434550000,250000,8,6,3`,
`OTA=FAST,30` and `OTA=NORMAL`. The iGate OTA firmware on `experiment/lora-ota`
at `ca82256` supports these signed commands. On 31 October 2026, the operator
verified signed `RXT=?` and `OTA=?` queries over RF to `GENATX`, with replies
`RXT=ON` and `OTA NORMAL ARMED=0 PROFILE=0`. OTA setting changes
(`PROFILE`, `FAST`, `NORMAL`) still require radio validation.

The sender implementation is in `command_auth.go`. One 32-byte Base64URL key
is stored per target in `remote_command_credentials` (fork migration 30, consolidated by migration 31).
Upstream independently used version 30 for the serial KISS default repair.
Migration 31 runs both idempotent steps so databases from either history
converge without replacing stored keys or counters. Migration 32 adds
`signed_target` and backfills existing rows from `target_call`, preserving keys,
counters and timestamps. Create/update normalize the signed identity with
`NormalizeTargetCall` (maximum 9 characters). On create, empty or omitted
defaults to the RF target. On API update, omitted or null preserves the stored
signed identity; an explicit empty string defaults to the RF target.
Changing the identity does not reset the counter.

The counter belongs to the key, not to the entry. Migration 33 adds
`remote_command_key_counters`, keyed by the full SHA-256 of the decoded key
(the key itself is not stored there), and seeds it from existing entries.
Each signed command takes the next value above both the entry's counter and
the key's recorded counter. Deleting and recreating an entry, renaming it, or
pasting the same key again therefore continues the counter; an iGate would
otherwise silently ignore counters it has already accepted. A spare board
sharing a deployed board's key draws from the same sequence. Pasting a
different key resumes that key where it last stopped, 0 for a new key.

Counter resynchronisation (`counter_sync.go`, `command_counter_sync.go`)
covers what Graywolf cannot know: a new key, or a lost database. When no
counter is recorded for the key, the first signed command is preceded by the
unsigned query `?RCC <nonce>` (8 base-36 digits), and the panel shows
"Synchronising the command counter..." for at most 20 seconds. An iGate with
firmware `fw-ota2.3-20261213` (14:55 UTC build) or later answers its
authorised controller only with `RCC <highest accepted counter> <nonce>
<tag>`. The tag is HMAC-SHA-256 under the command key over the domain
`LORA-APRS-RCC`, version byte 1, then controller (with SSID), the iGate's
signed identity and the nonce as length-prefixed strings, and the counter as
8 big-endian bytes, truncated to 12 bytes and Base64URL-encoded. The trailing
` *xy*` marker of iGate answers is not authenticated. Graywolf accepts an
answer only when the tag verifies and the nonce is one it sent to that
station within 15 minutes, and only ever raises the counter. Firmware without
this answer stays silent; the command is then signed after 20 seconds with
the counter Graywolf has.

The same answer is sent unprompted when an iGate receives a signed command
whose counter is older than its 64-value replay window: such a command is not
run, and the answer names the refused counter as nonce. Graywolf then signs
that command again above the reported counter and sends it once, if it is
less than 10 minutes old. A command is never sent again on silence alone, so
a command whose reply was lost is not run twice. Verified over RF on
13 December 2026 with a TTGO: `?RCC` after the counter was erased, and the
automatic resend of a command refused at counter 2 against an iGate at 101.

The credential dialog exposes both the RF recipient and signed identity.
Changing the RF recipient updates the existing credential by ID, retains its
counter and key, and navigates to the destination DM. Conversation routing
preferences are not moved; operators must verify the destination's route and
channel before sending. A duplicate recipient is rejected without merging keys.
The REST read shape never contains the secret. `ReserveEnvelope` advances the counter transactionally
before returning the signed body; an ambiguous send failure consumes the
counter instead of risking reuse. The server then submits the body through
`messages.Service.SendMessage`, so the selected native TNC2, KISS or APRS-IS
message route remains authoritative. Selecting a channel does not override the
conversation send path: a LoRa-only target normally needs the conversation set
to `RF only` as well as the intended LoRa channel.

The UI components are `RemoteCommandPanel.svelte` and
`RemoteCommandCredentialModal.svelte`. The panel is target-scoped to the open
DM and passes its selected channel to `POST
/api/remote-actions/commands/{target}`. A queued response means only that
Graywolf accepted the APRS message; an ordinary APRS ACK is not treated as an
authenticated application result.

For receiver diagnostics, the RXT firmware's `src/query_utils.cpp` logs
`Remote command authentication rejected: <reason>` using
`REMOTE_AUTH::statusText`. The APRS `AUTH FAILED` reply does not distinguish
bad tags, malformed envelopes, disabled authentication or storage failures.
Replay counters are handled separately and silently ignored in the current
firmware; they must not be diagnosed from `AUTH FAILED` alone.

## Schema (migration 16)

`pkg/configstore/migrate_remote_actions.go`. Two tables, raw SQL so
the FK and the index can be expressed precisely:

| Table | Columns | Notes |
|---|---|---|
| `remote_otp_credentials` | `id`, `name` (UNIQUE), `secret_b32`, `algorithm`, `digits`, `period`, `created_at`, `last_used_at` | TOTP secret stored plaintext per the single-user-station design. `secret_b32` is never echoed back after Create. |
| `remote_action_macros` | `id`, `target_call`, `label`, `action_name`, `args_string`, `remote_otp_credential_id` (nullable FK), `position`, `created_at`, `updated_at` | `target_call` indexed for per-thread lookup. FK has `ON DELETE SET NULL` — deleting a credential demotes its macros to "manual OTP" instead of orphaning them. |
| `remote_command_credentials` | `id`, `name`, `target_call` (UNIQUE), `signed_target`, `secret_b64url`, `key_id`, `last_counter`, timestamps | CA2RXU HMAC key and sender anti-replay state. RF recipient and signed identity are distinct; secret is write-only through REST. |

The two matching Go models in
[`../../pkg/remoteactions/models.go`](../../pkg/remoteactions/models.go)
are intentionally **NOT** registered with AutoMigrate; migration 16 is
the single source of truth.

Migration version 16 follows version 15 (inbound `actions_tables`).
See [`code-map.md`](code-map.md#configstore) for the full migration
ledger.

## REST surface

All routes under `/api/remote-actions/`. Op IDs in
[`../../pkg/webapi/docs/op_ids.go`](../../pkg/webapi/docs/op_ids.go);
swagger tag `remote-actions`.

| Method | Path | Op ID | Notes |
|---|---|---|---|
| GET | `/api/remote-actions/credentials` | `listRemoteOTPCredentials` | Wire shape strips `secret_b32`. `used_by[]` carries distinct target callsigns of bound macros (single scan via `CredStore.UsedBy`). |
| POST | `/api/remote-actions/credentials` | `createRemoteOTPCredential` | Validates base32 (case-insensitive, whitespace tolerated); 409 on UNIQUE name collision. |
| PUT | `/api/remote-actions/credentials/{id}` | `updateRemoteOTPCredential` | Empty `secret_b32` leaves stored secret untouched. 404 when row gone. 409 on name collision. |
| DELETE | `/api/remote-actions/credentials/{id}` | `deleteRemoteOTPCredential` | 409 when `len(used_by) > 0`. |
| GET | `/api/remote-actions/macros?target=CALL` | `listRemoteActionMacros` | Target uppercased server-side. Sorted by `position ASC, id ASC`. |
| POST | `/api/remote-actions/macros` | `createRemoteActionMacro` | Validates target callsign + action name + args length. |
| PUT | `/api/remote-actions/macros/{id}` | `updateRemoteActionMacro` | Partial update with mixed semantics — see DTO doc on `RemoteActionMacroRequest`. **Position is ignored on PUT**; `/macros/reorder` is the sole owner of ordering. |
| DELETE | `/api/remote-actions/macros/{id}` | `deleteRemoteActionMacro` | 204 on success. |
| POST | `/api/remote-actions/macros/reorder` | `reorderRemoteActionMacros` | Body `{target_call, ids[]}`. Each id must resolve to a macro for that target; an unknown id rolls the transaction back and returns 400. |
| POST | `/api/remote-actions/otp/{credId}` | `generateRemoteOTPCode` | Returns `{code, expires_at}` (RFC3339 UTC, inclusive upper edge of current TOTP step). Bumps `last_used_at` (non-fatal on error). |
| GET/POST | `/api/remote-actions/command-credentials` | list/create command credential | Lists safe metadata or installs one key for a target. |
| PUT/DELETE | `/api/remote-actions/command-credentials/{id}` | update/delete command credential | Empty secret preserves the key; replacing it resets the sender counter. |
| POST | `/api/remote-actions/commands/{target}` | `sendRemoteCommand` | Reserves a counter, signs a format- and length-validated command and queues it through Messages. |

## Wiring

`pkg/app/wiring.go`:

1. `wireRemoteActions(ctx)` — runs after `wireActions`. Failure is
   non-fatal: logs and returns nil so the rest of the app boots. The
   webapi handlers fall back to 503 via `requireRemoteActions` when
   `App.remoteActions` is nil.
2. `apiSrv.SetRemoteActions(a.remoteActions)` — runs before
   `apiSrv.RegisterRoutes(apiMux)` so handlers see the service on
   the first request.

The composition root (`pkg/remoteactions/Service`) holds two stores
(`CredStore`, `MacroStore`) and a logger. There is no goroutine, no
scheduler, no inbound hook — outbound fires are synchronous and
piggy-back on `pkg/messages`.

## Cross-references

- Inbound counterpart: [`actions.md`](actions.md)
- Messages send path: see [`code-map.md`](code-map.md) row `messages`
- Single-user-station design rationale (plaintext secrets, no rate
  limit on OTP generate): consistent with inbound `otp_credentials`
  table.
- Original design intent: `docs/superpowers/specs/2026-05-03-messages-action-sender-design.md`,
  Phase A plan `docs/superpowers/plans/2026-05-03-messages-action-sender.md`.

## LoRa firmware updates in Messages

The authenticated-command panel opens `RadioOtaModal.svelte` with **Update
firmware over LoRa**. The browser uploads an application image to Graywolf;
it never opens USB. Routes under `/api/radio-ota/{target}` handle station
settings, upload/start, progress and pause. `pkg/webapi/radio_ota.go` resolves
the RF recipient, controller and stored signed identity. GET reports
`engine: native-go`; it performs no hardware access or external runtime probe.

`pkg/radioota/` now implements the transfer natively in Go:

- `service.go`: private settings, immutable attempt files, persistent counters,
  job lifecycle, boot-proof validation and exclusive job reservation.
- `protocol.go`: end-to-end HMAC domain `LORA-APRS-OTA2`, routed HMAC domain
  `LORA-APRS-OTA-HOP1`, strict identities/lengths/nonces and boot replies.
- `bridge.go`: `go.bug.st/serial`, RTS/DTR initially low, Unix exclusive open,
  bounded console reads, `OTABRIDGE 921600` handshake from 115200 and cleanup.
- `native.go`: profiles, HELLO, 128-byte uncompressed page bursts, bitmap
  repair, durable recovery, activation, confirmation and fresh-session readback.

No Python, PySerial, interpreter discovery or subprocess is required or used.
The archived `reference-python/` and `reference-python-tests/` files are retained only as development references;
they are neither embedded in the binary nor extracted into new attempts.
`testdata/reference-vectors.json` contains frozen vectors from the independent
client, with its commit and source hashes. Go tests compare both codecs and
actual pre-activation engine emissions, direct/routed and for all board IDs.
Tests also run complete simulated cycles with an empty executable search path.
This is software verification, not an RF flash validation of the Go engine.

The operator must explicitly select TTGO LoRa32 V2.1, Heltec V3 or QRP Labs
LightGateway Plus. No board is silently selected for old settings. The board ID
is retained in job.json and the image event and sent in the manifest. Header
validation distinguishes ESP32 from ESP32-S3, not Heltec from QRP Labs. The
receiver checks its board ID too. Only the separate TTGO CLI cycle has physical
validation; Heltec/QRP bench tests and the Go 128-byte path remain to validate.
FORMAT is explained according to its operation, never automatically blamed on
the model; logs retain op/status/offset/payload length.

Station settings, counters and attempt files live in `radio-ota/` alongside
the config DB. Secrets are private, never returned to the browser, and temporary
key files are removed at attempt completion. The APRS command secret remains
in `remote_command_credentials`; binary HELLO counters are separate and persist
`max(Unix time, saved counter + 1)` before transmission. Corrupt/exhausted counters
fail closed. Never reset radio anti-replay state to reconcile clients.

One job owns the bridge. Configured TNC2 (including flags), KISS, GPS and weather
serial ports are rejected. Radio-setting mutations are locked during a job;
a second signed command to its target is rejected. Automatic preparation runs on the configured common normal profile before
firmware transfer: signed role commands use the reserved USB bridge and the
existing credential store/counters, bypassing the generic APRS retry queue.
Keys must already be provisioned; no key is generated or distributed. The
firmware suppresses ordinary APRS forwarding while its OTA session is active. The local USB bridge is the controller,
never the remote target. TCP TNC2 does not carry firmware blocks.

**Served by** also works when the controller does not hear the target: the
serving station is then the last relay of the route (`Settings.lastRelay`).
`serveImage` probes it with GET_STATUS at offset 0x53525602 before touching the
target, and does not send it PREPARE_FAST, since it follows the profile change
it relays. `followServing` reads the offsets of its untagged queries as
progress; only the target's signed WINDOW_FINISH reply permits activation.

Behind other relays (`len(e.chain) > 0`), its orders and reports take the route
too: `followChain` replaces `followServing`. The controller stays on the normal
profile, never sends on the transfer profile once the serving starts, and needs
`BRIDGE WATCH ROUTE?` support. The 65th byte of SERVE is then the number of
seconds (5-45, `orderWindow`) the station listens for a pause or restart order
after one report in four. After 150 s of silence Graywolf asks for its status;
after ten minutes it gives up and the operator resumes.

**Cascade campaigns** (`campaign_cascade.go`): pending steps are sorted by the
number of relays, and a step gets `ServeFrom` = last relay when that relay holds
the same SHA-256, from this campaign or from its last successful job. A refusal
before any transmission falls back to the relayed transfer.

**Compressed pages** (`compressed_pages.go`): the engine first offers coding 1
(47-byte WINDOW_START). FORMAT or BUSY makes it start again with the plain
image, for older firmware or an interrupted plain transfer. Offsets, progress
and WINDOW_ACTIVATE count container bytes. A depot slot keeps the container.
Before serving, the engine reads the container sizes with DEPOT_STATUS at
offset 1 (ignored by earlier firmware, whose shorter answer means none) and
names the container size in both WINDOW_START and SERVE. If the target refuses
coding 1, SERVE names the image size and the serving station decodes the pages.
Never used for group transfers, patches or an image served from the running
application.

**Older versions** (`version_order.go`): refused after the authenticated HELLO
unless `allow_older` is set. The manifest then goes with offset 1; firmware
that predates the check answers FORMAT and gets it again with offset 0. Both
repositories test the rule with the same `version_order.txt`.

For all **Served by** updates, `pkg/radioota/serve_reports.go` handles
authenticated progress on the normal profile. A server signals support in
GET_STATUS (offset and written both 0x53525601). If the controller also
answers `BRIDGE WATCH?` and its configured service RX profile matches the
job, the signed SERVE body gets a 65th byte of 1. Otherwise the controller
keeps listening to target ACKs on the transfer profile. The target needs
no change. WATCH retains exclusive USB ownership for the job while ordinary
APRS processing resumes. Reports use the serving station's key and nonce,
with a strictly increasing sequence in the SERVE_STATUS offset. The job
records `serve_watching`, `serve_report`, and `serve_repairs`. After 150 s
without a valid report, or for pause or restart, Graywolf switches back to
the transfer profile. After a timeout, the next authenticated WINDOW_QUERY
ACK advancing the durable position resumes WATCH if pages remain. Sequence
and repair counters survive that switch. A terminal report still requires
authenticated WINDOW_FINISH from the target before activation.

**Lost exchanges** (`native.go`). A missing answer never ends a job by
itself: Graywolf looks for the station on the other radio profile, or waits
for its session to expire, opens a new one and restores the image in
progress. The activation is sent again while the station still runs its old
firmware. An interrupted serving station is stopped and started again from
the durable position, up to three times. A controller that refuses to
transmit is retried for five minutes. A HELLO refused with status 14 carries
the station's highest counter, and Graywolf resumes above it.
`exchange_faults_test.go` runs every order against a lost request, a lost,
repeated or late answer, and a restart of the station. A new `op...`
constant without these cases fails the test.

**Operator-signed manifest** (`pkg/radioota/manifest.go`). With an OTA
signing key in `radio-ota/ota-signing-key.json` (0600), every attempt sends a
168-byte Ed25519 manifest (op 43) before each WINDOW_START, link recoveries
included: format, package type (0 complete image, 1 delta), key id, board,
final image size and SHA-256, base SHA-256 (zero for a complete image), issue time, version (at most 24 ASCII
characters, refused rather than cut) and the signature of
`LORA-APRS-OTA-MANIFEST-v1` followed by bytes 0-103. Before signing, the image
must carry exactly one `LORA-APRS-OTA-BOARD:` marker naming the selected board
(Heltec V3 and QRP Labs share the ESP32-S3 header). A manifest already issued
for the same board, image, version and key is reused byte for byte from
`radio-ota/manifests/`, so an interrupted transfer resumes against the copy the
station kept. A station signals support in GET_STATUS (offset and written both
0x534D4601); older firmware receives the image unsigned and the job records
`manifest_unsupported`. Option `unsigned` sends no manifest. Station refusals
6-12 (signature, key, required, mismatch, unsupported, board, wrong base) reach the job
error as text. The key is created, exported (the only backup of its secret),
restored and removed from the OTA window; an existing key is never replaced.
Stations hold two public keys and the `required` policy in NVS, set only from
their WebUI or USB console (`OTASIGNKEY`, `OTASIGNREQUIRE`, `OTASIGN?`).

**Signed delta base check** (`checkDeltaManifest` in `manifest.go`,
`checkRunningBase` in `native.go`). Package type 1 carries the base image
SHA-256 at bytes 44-75. `/preflight` takes it as the `delta_manifest` query
parameter: `Service.Start` verifies the operator signature and the candidate
before opening USB, then the engine compares the base with the running SHA-256
of the authenticated HELLO. A mismatch fails the preparation and still releases
the sessions; the check sends neither manifest nor patch.

**Delta patch creation** (`pkg/otadelta`, `pkg/radioota/delta.go`). `Create`
is a Go port of detools' bsdiff; its output must stay byte-identical to
`detools create_patch -c none` (vectors in `testdata/`, real firmware through
`OTA_DELTA_FROM`, `OTA_DELTA_TO` and `OTA_DETOOLS`). `Pack` cuts the patch into
the 4096-byte deflate pages the station already decodes. `POST
/api/radio-ota/{target}/delta` takes the final image, finds the base by SHA-256
(default: the last authenticated running image) in `radio-ota/bases/` or in an
earlier transfer's `firmware.bin`, rebuilds the image from the packed bytes as
a check, then keeps the patch and its signed manifest in `radio-ota/deltas/`.
An unknown base answers 409; `/delta-base` uploads it. Room: 0x38000 on TTGO
(partition `delta0` of table P2), one depot slot (0x1E0000) on 8 MB boards.

**Delta patch transfer** (`update`, `applyPatch` in `native.go`). Starting with
`delta_base` sends the patch already created for that base instead of the
image; `delta_slot` (1 or 2, default 1) is the depot slot that holds it, and a
TTGO only has slot 1. The engine checks the running base, reads the room of the
station (op 44), selects the slot (op 41), sends the signed manifest, then the
patch as a windowed transfer that resumes like an image. Op 45 starts the
reconstruction and is polled every 2 s, for at most 10 min; the station keeps
answering by radio. Activation, confirmation and rollback are then those of a
complete image. Status 5 or 9 at WINDOW_START means that the slot holds another
transfer: the job error names `replace_existing` as the way out. After a lost
link the slot is selected again before resuming. Requires firmware OTA2.6.

Options `replace_existing`, `require_offline`, `exercise_confirm_timeout` are
per-attempt and default false; `expected_version` is required. Replacement
explicitly destroys the inactive candidate checkpoint. Normal mode confirms
immediately. Advanced validation waits 190 seconds for rollback, verifies the
old boot, reactivates and confirms. Success requires the expected version/SHA,
matching active/boot partitions, pending=false, a fresh authenticated HELLO,
engine completion and controller bridge-off acknowledgement. A full byte count
is not proof of installation. Pause is cooperative before activation. Cleanup
failures are not a clean pause; the public job reports unconfirmed restoration.
Closing the browser leaves the native Go job running; it cannot leave a detached
Python process after a Graywolf crash. On restart an unfinished job is marked
interrupted; no blind activation/retry is performed.

The image descriptor may name ESP-IDF, not the radio version; never infer the
expected version from it or a filename. Browser SHA is available on localhost
or HTTPS; plain HTTP LAN clients still upload and use the authoritative server
SHA. Draft settings stay in memory per target, not browser storage; polling
never replaces edits, and outside clicks do not dismiss the OTA modal.

**Generate route key (initial setup)** uses browser crypto.getRandomValues for
32 bytes encoded as 43 Base64URL characters. It does not provision devices.
Normal updates reuse the existing shared route key; blank preserves the saved
key even when saving a direct route or changing relays. Direct transfers do not
use the retained key. A replacement requires explicit browser confirmation.
Saved secrets remain write-only; copy failures select the visible draft for
manual Ctrl+C. Initial keys are provisioned before deployment, not by visiting
remote relays during each update.

Reference duration: about 63 minutes to write/verify 1.78 MB at 160 bytes;
whole-image timing at 128 bytes is not yet measured. The roughly 71-minute
laboratory cycle included deliberate rollback. The relay is unavailable for
APRS traffic during the operation. These are not guaranteed update durations.

The full preparation plan and audit remain
[`../FUOTA_ORCHESTRATION_PLAN_FR.md`](../FUOTA_ORCHESTRATION_PLAN_FR.md) and
[`../FUOTA_ORCHESTRATION_AUDIT_FR.md`](../FUOTA_ORCHESTRATION_AUDIT_FR.md).
Operator instructions: [English](../handbook/radio-ota-en.html) /
[français](../handbook/radio-ota-fr.html), also available as PDFs.
Validation: `go test -race ./pkg/radioota ./pkg/webapi`, plus the simulated browser
flow `scripts/screenshots/radio-ota-test.mjs`. Agree hardware availability and
actual profiles/power/versions before any RF test; software checks do not
validate the new Go implementation on cards.


### Campaigns and group transfers

`pkg/radioota/campaign.go` runs stored updates one at a time: per-station
consent (`Settings.Campaigns`), optional time window, stop at the first error,
no automatic resume after a restart. Images are kept in `radio-ota/campaign/`.
REST: `POST /api/radio-ota/{target}/campaign`, `GET`/`DELETE
/api/radio-ota-campaign`, `POST …/start` and `…/pause`.

With `broadcast=true`, `campaign_group.go` first sends an image shared by two
to four pending steps once (`group.go`). Each station has its own
authenticated session, manifest and `WINDOW_START`, then a signed `GROUP_JOIN`
(46) carrying a random 8-byte group identifier. `GROUP_DATA` (47) and
`GROUP_PARITY` (48) carry that identifier and no key: the SHA-256 of the
manifest is what protects the image. After each page the controller asks every
station for its bitmap and sends as many Cauchy Reed-Solomon rows over GF(256)
as the worst one has holes. Nothing is activated by the group transfer. If it
fails, the individual steps still run.

### Route preparation and non-destructive preflight

Native OTA diagnostics include `usb_tx`, `usb_tx_complete`, `usb_read`,
`usb_rx`, `usb_rx_partial`, `usb_read_error` and `usb_write_error` in each
attempt's existing `transfer.jsonl`. The optional bridge trace callback is
installed before the USB handshake. `serial_trace.go` summarizes binary RF
frames without payloads or HMACs, redacts long encoded tokens in console text,
and bounds retained diagnostic text. Partial reads record lengths, not raw
fragments. `bridge_tx_timeout` identifies a missing local controller `TXDONE`
with the block offset and wait duration. Driver write completion is not an RF
receipt. One missing `TXDONE` during a page emits `block_unconfirmed` and the
page goes on: the bitmap then repairs that block if it did not go out. Two in a
row count as a lost link.
Tests cover fragmented replies, absent TXDONE, I/O errors, secret redaction
and a full simulated cycle with trace persistence. Hardware diagnosis remains
to be performed. Operator paths and sharing precautions are in the OTA guides.

`preparation.go` sends signed `!RC1` APRS frames through `TXRAW` on the reserved
controller USB bridge. It uses `CommandCredentialStore.ReserveEnvelope` through
a server-provided signer, with the RF recipient and signed identity checked
separately. The operator enters each relay by its on-air name; when the
settings are saved, and again before a route check or update, Graywolf looks
up that name's command credential and stores its signed identity in `via`
(chain: `callsign`) and the typed name in `relay_recipient` (chain:
`recipient`) when they differ. `via` remains the signed Callsign-SSID used by
the binary route. A name without a credential is kept as typed and route
preparation reports the missing key. The relay needs
its own existing authenticated-control credential in Graywolf. Route members'
commands and credential mutations are blocked during checks and updates.

Before binary HELLO, the engine reads `OTA=?`, requires NORMAL/ARMED=0,
reads `OTA=ROUTE?`, changes RELAY/VIA or direct OFF only if needed, and reads
back the role. These persistent role changes are explicitly announced before
launch and recorded in `roles_changed`; they are not silently rolled back.
`relay_roles.go` keeps the relay roles set by this Graywolf in
`radio-ota/relay-roles.json`, written before each `OTA=RELAY` command. When the
route of a target changes, the preparation first reads `OTA=ROUTE?` from every
relay its route no longer names, through the path that was used to configure it,
and sends `OTA=ROUTE,OFF` only if that relay still serves this controller and
target. A relay that does not answer or refuses is listed in `relays_kept`, does
not stop the update, and is asked again at the next preparation; those switched
off are in `relays_cleared`. The list is not part of a backup. When it does not
exist, it starts from the last prepared route of each station.
Application text replies are source/addressee checked but **not authenticated**.
APRS ACKs and replies for other command categories are ignored; buffered older
replies are cleared. Retries are bounded at three and reserve fresh counters.
The firmware has no request identifier in application text replies, so exact
cryptographic correlation is not claimed. Readiness requires the subsequent
fresh binary HMAC roundtrip, including the shared route key when relayed.

`POST /api/radio-ota/{target}/preflight` accepts the chosen image for local
format/size checks, expected version and the same saved settings. It does not
send START/DATA/ACTIVATE, does not discard a candidate, and ignores destructive
and rollback flags. It can configure the selected persistent roles. After HELLO,
it sends nothing for 65 seconds to let both firmware 60-second sessions expire,
then reads NORMAL/ARMED=0 again from relay and target. The elapsed timer alone
is not a readiness proof. The relay cannot carry APRS traffic during this wait.
`normalState` accepts both PROFILE=0 and PROFILE=1 when NORMAL/ARMED=0 is
reported; PROFILE indicates whether a temporary profile was selected, not
whether the node is currently transmitting on it. Refusals distinguish an
armed session from FAST and retain the complete reported state. The UI
explains that saved firmware progress is retained. The rendezvous release
path uses RELEASE plus a radio-state proof rather than the fixed wait.
Only successful proof, observed idle state and controller bridge cleanup produce
job state `ready`, distinct from firmware state `succeeded`. The result persists;
settings changes mark it stale. Every actual update prepares/rechecks the route
again, rather than trusting an old check. Check/progress/role changes and each
committed firmware page are persisted for interruption diagnosis.

The normal profile must be compatible on the whole route. Lack of response is
not diagnosed uniquely as frequency mismatch: credential, path, RF format and
radio conditions can also cause it. Such uncertainty prevents firmware transfer.
The bridge cannot independently report the local card identity, so the stable
USB link must be associated with the controller during initial setup. Dynamic
Linux ttyACM/ttyUSB names are rejected in favour of stable device links.
Control replies currently support the legacy text radio envelope; exclusively
native/compressed repeats can cause preparation to be refused. The binary OTA
path is independent of this text-envelope limitation. No firmware is modified
by implementing these controls; their complete hardware sequence remains to test.

### Moving authenticated control between computers

Settings → Storage exports and restores the database together with the
portable part of `radio-ota/` (see "Backup & Restore" in
[code-map.md](code-map.md)). Both counter domains are handled at restore:

- Command counters (`CommandCredentialStore.ResyncRestoredCounters`, applied to
  the staged database): each key keeps the highest counter known here or in the
  backup, and its `remote_command_key_counters` row is removed. The next signed
  command is therefore preceded by `?RCC`, which raises the counter to the one
  the station holds. This covers commands signed after the backup on another
  computer.
- FUOTA HELLO counters (`radio-ota/counters/`): a restored file never lowers an
  existing one. They also start from the clock, so the clocks of both computers
  must be right.

Firmware accepts one configured controller identity: two Graywolf must not run
at the same time with the same callsign and keys. Station settings name the
controller's USB port, which must be selected again on another computer.

A station whose firmware does not answer `?RCC` keeps the counter of the
backup. If it has accepted newer commands since then, it ignores the first ones
from the restored Graywolf.


### Keep the OTA form across incoming-message refreshes

The modal owns an AbortController for each opening/target generation. Closing
or switching targets cancels browser requests, resets the local busy state on
initialization, and rejects late results from an earlier generation. This does
not cancel a server-side radio operation. Requests time out after 15 seconds
(60 for image uploads); an ambiguous POST timeout requires reading status before
retrying. Status polling avoids overlapping reads and retries initialization
after a failed initial read. Mutation replies invalidate older status snapshots.
Response parsing preserves server JSON error messages and the HTTP status when
an error response is not JSON. Malformed JSON on a successful HTTP response is
an explicit error, never an empty success. Body-read cancellation and transport
errors propagate unchanged; the request timeout remains active during reading.
Only running jobs have a progress bar; persisted terminal results are labelled
Previous attempt with station/start time, without an active-looking 100% bar.
Request errors appear in the fixed modal footer, visible even when the form is
scrolled to the bottom. The drawer browser test checks desktop/mobile bounds
and the computed theme danger color, including outside the form's `.ota` block.
Relay and target must have distinct Station-tab Callsign-SSIDs: the firmware
rejects identical route peers in `RF_ROUTE::setRadioRoute`, independently of
tactical RF names. Graywolf reports this explicitly before starting a job;
removing its guard would not make shared-identity routing work.
Tests: `scripts/screenshots/radio-ota-lifecycle-test.mjs` (same-component reopen,
target switch, late replies, stalled POST, history reload and active completion),
plus request-abort/timeout tests in `radioOta.test.js`.

Settings responses omit an empty `relay_recipient`. Normalize it to an empty
string after GET, save and draft restoration: binding `undefined` to the input
raises Svelte `props_invalid_value` and interrupts the route editor, including
its key controls. `scripts/screenshots/radio-ota-drawer-test.mjs` exercises the
actual command drawer with omitted fields, saves, reopening and retained route
keys. Browser mocks must match the server's `omitempty` responses.

`RadioOtaModal.svelte` derives primitive station/open values before its
initialization effect. A parent `conversation.key` getter can track the whole
conversation object; replacing that object during APRS refresh used to rerun
the effect even for the same station, clearing the selected image, version and
per-attempt checkboxes. Same-station refresh now only updates server progress.
The browser fixture `web/tests/RadioOtaPreview.svelte` replaces a conversation
object while keeping its key and asserts preservation of File/version/options.
The test failed with the original code and passes with the primitive boundary.
Actual station changes or reopening still initialize a new attempt.

The selected filename is also exposed in a read-only text field for copying;
clicking a native file-input filename opens its picker instead of selecting
text. Empty picker changes/cancellation keep the already selected File;
**Remove selected firmware** explicitly clears it. None of these UI actions
transmit firmware or operate a radio.


The operator's initial card preparation order and the bench configuration
example are in [the French handbook](../handbook/radio-ota-fr.html#ordre-preparation)
and [the English handbook](../handbook/radio-ota-en.html#preparation-order).
Prepare the remote relay then target; the local controller is ready before
radio operations. Updating the relay's own firmware is not a prerequisite
for configuring its route role. These instructions describe required settings,
not a live readout or proof of the bench cards' current state.


### Different service profiles (rendezvous)

When the target's service profile differs from the controller and relay
profile (`Settings.TargetNormal`), `pkg/radioota/rendezvous.go` moves the relay
to the target's profile for the operation, then returns it to its own service
and verifies it. It needs coordination v1 in the unified firmware
(`4.0.2RXT-OTA2` and later): operations 32 state/challenge, 33 rendezvous,
34 monotonic keepalive, 35 non-destructive release. The relay key is resolved
through the existing credential store. USB `RADIOSERVICE` and `RADIOPROFILE`
distinguish the controller's configured service from its applied profile.

The relay holds the target's profile under a 60-second lease renewed every
25 s (each keepalive may be asked three times), and returns to its own service
by itself when the lease lapses. The candidate is confirmed right after its
boot proof; the target's service profile is verified afterwards. After a lost
link the rendezvous is established again from the service profiles before the
transfer resumes. A rendezvous uses a single relay; the common-profile path is
unchanged when `TargetNormal` is absent.

Validated on the bench on 14-15 November 2026 (three TTGO LoRa32 V2.1,
433.775 / 434.100 MHz): full image transferred in two sessions with resume,
five link losses recovered, confirmed and read back, relay and controller read
back on their own service. No field validation yet.

#### Relay chains

OTA profiles accept SF5-SF12. The target-specific UI and backend keep SF7 as
the minimum for TTGO/SX1278 target service and transfer profiles; QRP Labs
(SX1268) and Heltec V3 (SX1262) can select SF5/SF6. A target model says nothing
about the USB controller or relays. The controller validates PROFILEDEF in its
own firmware. For SF5/SF6 transfer, preparation also sends OTA=PROFILE to every
relay and the target, requiring exactly OTA PROFILE READY (RAM) before binary
negotiation. This validates support without switching profiles or writing Config;
APRS replies remain observations, not authenticated proof. Actual switching
still uses the existing HMAC PREPARE_FAST exchange and firmware chip limits.
No settings migration or firmware change is needed. SF5/SF6 paths have software
tests only, not a physical transfer validation.

"Further relays towards the target" adds relays after the first one, nearest
first, as `CALL-SSID` or `CALL-SSID:NAME` when a relay transmits under a
tactical name (at most three). Route preparation checks and configures each
relay in turn, reaching it through the relays already configured with an
explicit APRS path, with `OTA=RELAY,<target>,<previous>,<next>`; the target is
told to expect the last relay. The transfer itself is unchanged for the
controller, which only exchanges frames with the first relay; response delays
grow with each relay, up to 55 s, so that a repeated request arrives before the
station's idle session expires (60 s). `hello` takes a new counter for each
request and polls while the station answers BUSY, because a lost answer leaves
a session that expires 60 s after it opened. `endSession` gives up after three
unanswered requests (`session_end_unconfirmed`) and waits for that expiry. A
patch was installed through two relays on 26 December 2026
(`TestBenchDeltaChain`). Every relay needs firmware `4.0.2RXT-OTA2.2` or later,
the shared route key, digipeating enabled and an authenticated-control key in
Graywolf. A chain uses one common service profile: the rendezvous between
different service profiles is limited to a single relay.
# Shared station identity on a single relay

On one common service profile, a relay and target may sign as the same
station when their command keys and RF recipients are distinct. Enter the
relay tactical name as Via (for example FLGSTF); keep N7UV as both signed
identities. The relay needs firmware supporting tactical hop addresses.
The target still receives binary frames addressed to its signed identity.
The shared route key does not replace either station's command key.
