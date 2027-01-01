# Graywolf wiki

Index for cross-system questions about this repo. The wiki *navigates*;
the code, the operator handbook, and the plan files keep their existing
roles.

## When to use this wiki vs. other docs

| If you want | Look at |
|---|---|
| Where pieces connect, what runs where, what to touch when changing X | This wiki |
| Operator-facing setup, configuration, hardware, REST API reference | [`../handbook/`](../handbook/) (HTML, also at chrissnell.com/software/graywolf/) |
| Feature overview, performance numbers, project pitch | [`../../README.md`](../../README.md) |
| Why a subsystem was built that way (design rationale) | `.context/*.md` plan files |
| The Go<->Rust IPC wire format | [`../../proto/graywolf.proto`](../../proto/graywolf.proto) |
| What a single function does | The code |

## Pages

- [`system-topology.md`](system-topology.md) -- processes, ports, persistence, hardware surface, and deployment targets.
- [`code-map.md`](code-map.md) -- feature/concern -> file lookup, one table per component.
- [`build-pipelines.md`](build-pipelines.md) -- per-artifact build recipes (Go binary, Rust modem, web UI, proto codegen, OpenAPI, goreleaser, packages, in-app release notes).
- [`android-play-store.md`](android-play-store.md) -- Android release pipeline: signing, Play App Signing, the service account, tracks (closed testing on tag / open testing promote), the draft-app release status and the GRAYWOLF_PLAY_RELEASE_STATUS variable, version derivation, screenshots, and what's hidden on Android.
- [`invariants.md`](invariants.md) -- cross-cutting "if X then also Y" rules with reasons.
- [`glossary.md`](glossary.md) -- domain terms as graywolf uses them, with source pointers.
- [`actions.md`](actions.md) -- the `@@`-prefixed APRS Actions subsystem: trigger surface, classifier topology, source-aware reply, lifecycle, schema.
- [`remote-actions.md`](remote-actions.md) -- outbound Actions and authenticated iGate control; FR/EN operator guides cover identities, key fingerprints and OTA settings; the Messages drawer that fires `@@<otp>#<action>` at remote stations.
- [`rxt-telemetry.md`](rxt-telemetry.md) -- lossless LoRa APRS NDJSON/RXT input, extended textual identities, receive-only policy, configuration, health status, link lifetime, and portable Windows setup.
- [`lora-tnc2-transceiver.md`](lora-tnc2-transceiver.md) -- direct LoRa TNC2 reception and explicitly authorized TCP/serial transmission, including messaging and ACK ownership.

## Maintenance

Unnumbered messages, direct or tactical/group, use a fixed 30-second receive
deduplication window keyed by sender, addressee and text, independent of path and RF/APRS-IS
ingress (`pkg/messages/router.go`). Duplicate copies do not extend it. No
individual ACK is sent; intentional identical repeats inside the window are
also suppressed. Answers of CA2RXU stations end with a random tag such as
` *wt*`; their copies are suppressed for five minutes. Numbered messages retain the existing preflight deduplication.
In Messages, **Mark read** clears unread messages for the open or selected
conversations, including messages outside the displayed history. The
thread-specific read endpoint updates unread inbound rows and preserves
message contents and delivery status.

Operator details: [`../handbook/messaging.html`](../handbook/messaging.html).

The shared DM/tactical composer uses `web/src/lib/messageParts.js` for
UTF-8 byte budgets, line-break normalization and multipart text labels.
Labels use parentheses, not braces: `{` is APRS's message-ID delimiter and
would hide the body of an unnumbered tactical packet on receipt. Parts are
shown separately, not automatically reassembled. The composer occupies its
actual layout height; it does not overlay a fixed padding allowance in the
history. Browser regression coverage: `scripts/screenshots/message-thread-test.mjs`.

A stale wiki is worse than none, because it gets trusted. If you grep
for something this wiki should have answered, add it. If the wiki
disagrees with the code, fix the wiki in the same change. The triggers
are spelled out in [`../../CLAUDE.md`](../../CLAUDE.md).
