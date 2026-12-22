# Roadmap

- **Latest published release:** 2.8.0
- **Development baseline:** `main` after v2.8.0
- **Research input:** [competitive-research.md](competitive-research.md)

## Current status

| | |
| --- | --- |
| Latest published release | [v2.8.0](https://github.com/ausbitbank/twitch-live-notifier/releases/tag/v2.8.0) |
| `main` branch | v2.8.0 released; CI green |
| Next release | v2.9.0 or later |
| Active focus | v2.8.0 follow-up fixes, free OSS signing, signed installers |
| Shipped in v2.6.0 | Delivery insights, CSV history export, message presets, richer previews, quick pause/resume, matrix bulk controls, UI smoke tests |
| Shipped in v2.6.1 | Windows-safe dropdowns and native controls, mobile layout fixes, skip link/reduced motion, Settings monitoring health |
| Shipped in v2.7.0 | Routing matrix scroll retention, non-loopback dashboard token, check lifecycle and persistence fixes, internal module split |
| Shipped in v2.7.1 | JSON 404 for unknown API routes, in-browser demo link on the README and release notes |
| Shipped in v2.8.0 | Adaptive polling/wake detection, schedule reminders, missed-stream catch-up, ops alerts, groups and bulk plans, encrypted snapshots/backups, undo, SSE, Prometheus metrics, mention rules, per-game variants, template lint, milestones, update_on_change, VOD backfill/expiry, HTTPS/trusted proxies, native service install |

## Product principles

1. **No bot required for the core experience.** A Twitch username and a Discord
   webhook should still be enough.
2. **Local-first and private.** Core alerts and settings run on the user’s
   machine; no cloud relay is required.
3. **Webhook-native.** Use Discord webhooks for delivery and message management
   where possible.
4. **Multi-streamer, multi-destination.** One streamer can post to several
   labelled destinations; one destination can receive many streamers.
5. **Safe mentions.** Never allow accidental `@everyone`/role pings. Only
   explicitly configured IDs are mentionable.
6. **Once per stream, per destination.** Dedupe state must survive restarts and
   manual checks.
7. **Simple enough for a community manager.** Clear labels, live previews,
   sample posts, and no config-file editing.
8. **Cross-platform.** Windows, Linux, and macOS are first-class dashboard
   targets.

## Non-goals

- A general moderation, music, economy, or leveling bot.
- A full Streamcord/MEE6/Carl feature clone.
- Requiring a Discord bot or Twitch OAuth for basic alerts.
- A hosted SaaS in the near term.
- Live-role automation or Discord scheduled-event sync until an optional bot mode
  exists. (Going-live-soon reminders post Discord messages from Twitch's public
  schedule; they do not manage Discord events.)

## Priority definitions

- **P0:** Blocks reliability, safety, or meaningful adoption.
- **P1:** High-value parity or differentiation after P0.
- **P2:** Valuable expansion with larger scope/risk.
- **P3:** Nice-to-have or speculative.

## v2.2 — Reliability and community essentials

Goal: make the app dependable enough to recommend to a real community.

### P0: Docker / self-host package

**Shipped in 2.2.0.** Multi-stage image, compose volume, `/healthz`, Docker
guide, and multi-arch GHCR publishing are live.

Why: a desktop app cannot match cloud uptime when the machine sleeps. A small
Docker image lets a streamer run it on a VPS, NAS, or Raspberry Pi.

Deliverables:

- Multi-stage `Dockerfile`.
- `docker-compose.yml` with a persistent config volume and port `8787`.
- Healthcheck endpoint.
- `docs/docker.md` with VPS/NAS/Raspberry Pi instructions.
- Publish multi-arch images on release tags (at least `linux/amd64`,
  `linux/arm64`).

Acceptance criteria:

- `docker compose up -d` starts the dashboard and monitor with an empty config.
- Config survives container recreation.
- `GET /healthz` returns healthy/unhealthy with last check information.
- No webhook URLs appear in container logs.
- Documentation covers updating and backing up the volume.

### P0: Retry and rate-limit handling

**Shipped in 2.2.0.** Twitch retries, Discord 429 handling, permanent-error
classification, and destination health state are live.

Why: a transient Twitch or Discord failure should not lose an alert or hammer
the APIs.

Deliverables:

- Bounded retries with exponential backoff and jitter for Twitch 5xx/timeouts.
- Discord `429` handling using `Retry-After` / `retry_after`.
- Do not retry `401`, `403`, or `404` indefinitely; mark the destination as
  invalid and surface it in the UI.
- Per-destination status/error history.
- Tests using local mock servers for 429, 500, timeout, and 404.

Acceptance criteria:

- A `429` retries after the server-provided delay once, not in a tight loop.
- A failed post does not record `last_stream_id`, so the next check retries.
- A repeatedly failing destination does not block other destinations.
- Failures are visible in the activity feed and destination card.

### P0: Cross-platform single instance

**Shipped in 2.2.0.** Unix `flock` and the Windows named mutex are used by
`--serve`, `--check`, and the tray app.

Why: two instances monitoring the same config can race and double-post.

Deliverables:

- File-based single-instance lock for Linux/macOS `--serve`.
- Existing Windows mutex retained.
- If a second instance starts, either open the existing dashboard or exit with a
  clear message.
- Tests for lock acquisition/release and stale-lock recovery.

Acceptance criteria:

- Starting two `--serve` processes against one config results in one server.
- Killing the process releases the lock.
- A stale lock after a crash does not block a restart forever.

### P0: Role pings and mention controls

**Shipped in 2.2.0.** Role IDs, ping toggles, scoped `allowed_mentions`, and an
explicit everyone/here opt-in are live.

**Shipped in v2.8.0:** per-destination mention rules
(`always`, `first_of_day`, `none`) with optional game allowlist and cooldown,
plus mention warnings in template preflight.

Why: communities often want to ping an `@Live` role, not only the streamer.

Deliverables:

- Optional role IDs per destination.
- Optional streamer ping and role ping toggles.
- `allowed_mentions.roles` scoped to configured IDs.
- Optional `@everyone`/`@here` behind a confirmation and an explicit setting.
- Template placeholders for role mentions if useful (`{role_mentions}` or
  destination-configured roles).
- UI warnings and preview support.

Acceptance criteria:

- Only configured role IDs can be mentioned.
- `@everyone` remains impossible unless explicitly enabled.
- Tests assert the exact `allowed_mentions` payload.
- Preview clearly shows what will ping.

### P0/P1: Notification filters and quiet hours

**Shipped in 2.2.0.** Game/title rules, minimum viewers, quiet hours, allowed
days, cooldowns, first-stream-of-day, and alert delay are live.

**Shipped in v2.8.0:** per-route filters layered over
streamer filters; a rejected route records a filtered outcome while other routes
continue.

Why: competitors offer game/title filters and communities need control over
when alerts fire.

Deliverables:

- Include/exclude game or category rules.
- Title keyword allow/deny rules.
- Minimum viewers.
- Quiet hours and allowed days.
- Per-streamer cooldown and optional “only first stream of the day.”
- Optional alert delay (e.g. only after 5 minutes live).

Acceptance criteria:

- A filtered stream does not post but still updates live status.
- Quiet hours are evaluated in the user’s local timezone.
- Filter settings are visible and editable per streamer.
- Unit tests cover include/exclude precedence.

## v2.3 — Stream lifecycle and message power

Goal: match the most visible notification features competitors offer.

### P1: Stream-end cleanup

**Shipped in 2.3.0.** Stored message IDs, per-route cleanup policy, ended
messages, VOD links, and failure isolation are live.

**Shipped in v2.8.0:** ended-message VOD backfill
(`cleanup.backfill_vod`) and auto-deletion after a delay
(`cleanup.expire_after_seconds`), with persisted pending ended records.

Deliverables:

- Store Discord message ID per channel/destination.
- On stream end, optionally edit or delete the live message.
- Optional “stream ended” message with last title/game and VOD link where
  available.
- Per-destination cleanup policy.

Acceptance criteria:

- Deleting/editing uses the stored webhook message ID and token.
- A cleanup failure does not affect the next stream.
- Dedupe state still prevents duplicate live posts.
- UI previews/toggles the cleanup behavior.

### P1: Live message updates

**Shipped in 2.3.0.** Configurable edits with a 60-second minimum, interval
persistence, and offline stop behavior are live.

**Shipped in v2.8.0:** per-destination
`update_on_change` edits as soon as title/game change (never pinging) and
one-per-stream viewer milestone follow-ups after a known viewer baseline.

Deliverables:

- Optional periodic edit of the live message while the stream is live.
- Update viewer count/title at a configurable interval.
- Avoid rate-limit abuse with a minimum interval.
- Stop updates when offline.

Acceptance criteria:

- The same Discord message is edited, not reposted.
- Failed edits are retried according to the retry policy.
- Turning updates off leaves the original message untouched.

### P1: Custom identity and thread targets

**Shipped in 2.3.0.** Per-destination name/avatar overrides, `thread_id` posting,
and up to five link buttons are live.

**Shipped in v2.8.0:** per-stream forum threads via
`thread_name` with the resulting thread target persisted for edits and cleanup,
and route-level thread/identity/button overrides.

- Per-destination webhook username and avatar override.
- Post to a Discord thread/forum via `thread_id`.
- Optional link buttons/components where Discord supports them.

### P1: Per-route templates and template power

**Shipped in 2.3.0.** Route overrides, fallback syntax, custom/reorderable
fields, import/export, and duplicate-destination UX are live.

**Shipped in v2.8.0:** per-game template variants
(route > variant > destination), route-level cleanup overrides, and preflight
template/destination lint (placeholders, colour, empty content, Discord length
and field limits, mention warnings) shown with preview payloads.

- Template override per streamer→destination route.
- Conditional/default syntax, e.g. `{game|Just Chatting}`.
- Custom fields and reorderable fields.
- Template import/export and “duplicate destination.”

### P1: Secret storage and config UX

**Shipped in 2.3.0.** DPAPI/Keychain/libsecret-backed encryption, redacted
backups, restore-from-UI, and an optional dashboard token are live.

**Shipped in v2.8.0:** passphrase-encrypted backup
export/import (AES-256-GCM + PBKDF2-HMAC-SHA256, 600,000 iterations), encrypted
automatic snapshots (max 10 in `config-backups/` with a 0600 `backup.key`), and
undo for destructive changes (20-entry in-memory stack, revision conflict
checks, `POST /api/undo`).

- Encrypt webhook URLs using DPAPI (Windows), Keychain (macOS), and libsecret
  (Linux) where available.
- Export/import config with the webhook secret redacted by default.
- Optional local dashboard PIN/token.
- Backup/restore settings from the UI.

## v2.4 — Packaging, signing, and updates

Goal: make installation and upgrades feel like a normal desktop app instead of a
downloaded binary.

### P1: Installer, signing, and auto-update

**Shipped in 2.4.0.** Installers, packages, update checks, and optional signing
hooks are in place. **v2.5.0** adds checksum-verified self-update with a release
manifest, platform-aware swap/restart, and optional Ed25519 manifest signing.
Windows Authenticode and macOS Developer ID signing still require certificates;
macOS Developer ID requires a paid Apple Developer Program membership. A free
Homebrew/source-build path is included.

Deliverables:

- Windows installer (Inno Setup) plus the portable ZIP.
- Optional code-signing hooks for the Windows executable and installer.
- winget manifest template/generator.
- macOS `.app` bundle and optional notarization hooks.
- Linux `.deb` and AppImage packages.
- GitHub-release update check with version status and a download link.
- Optional self-replacing auto-update after signed builds are available.

Acceptance criteria:

- A non-technical Windows user can install, launch, and find the tray icon.
- SmartScreen warnings disappear when signed.
- An update can be installed without losing settings.
- The app reports its version and update status.
- Unsigned development builds still build, test, and release.

## v2.5 — Streamer import, scale, and safe updates

**Shipped in 2.5.0.**

### P1: No-login follows import

- **Export follows** bookmarklet/helper reads the user's existing Twitch
  following page in their browser. The app receives only a pasted list; no
  Twitch token, OAuth app, or backend.
- **Paste/file** import accepts plain text, CSV, JSON, and saved HTML up to 2,000
  unique channels, with batched validation, already-added detection, and
  optional destination assignment.
- The optional device-code sign-in remains a fallback when a public client ID is
  configured. Tokens stay memory-only.
- See [twitch-import.md](twitch-import.md).

### P1: Batched Twitch checks

- Aliased GraphQL batches (up to 20 logins per request, bounded concurrency)
  replace one request per streamer.
- The batch path retains retries, `Retry-After`, and single-channel fallback.
- Hundreds of streamers fit inside the normal poll window.

### P1: Verified auto-update

- Release manifest, OS/architecture-aware asset selection, SHA-256 verification,
  preflight, atomic swap, restart, and rollback.
- Windows detached helper, Linux raw/AppImage, macOS bundle swap, `.deb`/Docker
  guided paths, and update progress in the dashboard.
- Optional Ed25519 manifest signing via `UPDATE_SIGNING_KEY`.
- See [auto-update.md](auto-update.md).

### P1: Bulk management and routing

- Search, status filters, sorting, multi-select, and bulk
  enable/disable/delete/assign/unassign.
- Streamer × destination routing matrix with sticky headers and responsive
  overflow.

**Shipped in v2.8.0:** streamer groups (max 10 per
streamer, rename/delete, group filtering, bulk add/remove/set), dry-run
`POST /api/channels/bulk-plan` with route-loss warnings, and confirmation
warnings for destructive actions.

### P1: Onboarding and operations

- First-run setup checklist, webhook label suggestion, clearer empty states.
- Persisted delivery history with filters and Discord message links.
- Redacted diagnostics via Settings, `GET /api/diagnostics`, and `--doctor`.

**Shipped in v2.8.0:** adaptive polling (30s live /
45s recent / configured idle with jitter) and wake detection, going-live-soon
schedule reminders, 12-hour missed-stream catch-up, ops-alert watchdog with
heartbeat and health fields, SSE invalidation (`GET /api/events`), Prometheus
metrics (`GET /api/metrics`), optional HTTPS/trusted proxies, native service
install/uninstall/status, and a stored `language` preference.

## v2.6 — Dashboard polish and release confidence

**Shipped in 2.6.0.**

- Delivery insights for the last 24 hours, plus destination-filtered history
  and incremental loading.
- CSV history export with spreadsheet-formula protection.
- Hype, Minimal, and Cozy message presets.
- Richer Discord previews with spoilers, underline, strikethrough, and code.
- System theme, quick sidebar pause/resume, live card thumbnails, and an
  update-available indicator.
- Routing matrix per-row and per-column All/Clear controls.
- Draft webhook testing, unsaved-change guards, and keyboard focus polish.
- Playwright dashboard smoke tests in CI.
- Release-time Windows resource rendering and optional Twitch client-ID
  injection.

## v3.0 — Reach and advanced modes

### P2: Optional official Twitch API mode

Why: public GQL is convenient but fragile. Official Helix polling is more stable
and does not require a bot.

Deliverables:

- User-supplied Twitch Client ID/secret/app token.
- Helix `Get Streams` polling mode.
- Clear setup instructions and diagnostics.
- Fallback to public GQL if official mode is not configured.

Open question: official Helix polling vs EventSub. EventSub WebSocket requires
user OAuth, has connection/subscription limits, and can duplicate events; Helix
polling may be the better fit for unlimited streamers.

### P2: EventSub mode (optional)

- Twitch OAuth connect flow with loopback redirect.
- `stream.online` / `stream.offline` subscriptions.
- Dedupe by Twitch `message_id`.
- Reconnect/keepalive handling.
- Clear UI explanation of OAuth and subscription limits.

### P2: YouTube and Kick support

- YouTube Live via YouTube Data API.
- Kick live alerts via its public API where available.
- Platform-specific channel/destination fields.
- Shared template placeholders across platforms where possible.

### P2: Twitch Teams

- Subscribe to a Twitch Team and alert when any member goes live.
- Team-level destination routing.
- Dedupe by member + stream ID.

### P2: Optional Discord bot mode

Only if there is demand. A bot enables features webhooks cannot provide:

- Live role assignment/removal.
- Closing/creating Discord scheduled events from Twitch schedules.
- Discovering channel/role names.
- Editing messages without retaining webhook tokens.
- Approvals/moderation workflows.

This must be a separate opt-in mode with OAuth and clear permission scopes.

### P2: Team/manager configuration

- Shared config with multiple managers.
- Role-based permissions and audit log.
- Approval before posting for sensitive communities.

### P3: Analytics and hosted monitoring

- Delivery history persisted with message links.
- Failure-rate and latency dashboards.
- Optional hosted relay for users who cannot run a service.
- Privacy-preserving aggregate stats only if explicitly opted in.

## Cross-cutting engineering work

- ~~Add health endpoint and structured local logs with webhook redaction.~~ Done
  in 2.2.0.
- ~~Harden Discord rate-limit handling.~~ Persisted per-destination retry
  windows, proactive `X-RateLimit-*` handling, short-window inline retries,
  jittered fallbacks, and bounded check timeouts are implemented.
- Add `context.Context` cancellation to remaining network calls and shutdown.
- ~~Add Discord webhook health state and “disable after repeated failure” UI.~~
  Done in 2.2.0.
- ~~Add integration tests for multi-destination, retries, filters, cleanup, and
  role mentions.~~ Multi-destination, retries, filters, lifecycle/cleanup, and
  role mentions are covered.
- Expand committed Playwright UI tests for onboarding, settings, updates, and
  failure states. Dashboard smoke passes now cover editors, lifecycle controls,
  route templates, settings, update checks, and the dashboard token prompt.
- ~~Add release packaging and signed-artifact hooks.~~ Windows installer, winget
  manifests, macOS `.app`, Linux `.deb`/AppImage, and optional signing hooks are
  in place on `main`.
- ~~Batch Twitch polling and remove the one-request-per-streamer bottleneck.~~
  Aliased GraphQL batches with bounded concurrency are live.
- ~~Add checksum-verified in-app auto-update with platform-aware restart.~~ Live
  for Windows, Linux raw/AppImage, and macOS bundles, with guided paths for
  system packages and Docker.
- ~~Add no-login follows import and bulk routing.~~ Live via the browser helper,
  paste/file import, bulk actions, and the routing matrix.
- ~~Add persisted delivery history, redacted diagnostics, and `--doctor`.~~ Live.
- ~~Add Prometheus metrics, dashboard SSE invalidation, encrypted automatic
  snapshots, passphrase backups, undo, ops alerts, and native service install.~~
  Shipped in v2.8.0.
- ~~Add optional HTTPS and trusted-proxy support.~~ Shipped in v2.8.0.
- Keep `go vet` for Windows/Linux/macOS and race tests in CI.
- Evaluate code signing and reproducible builds before a wider launch.
- Consider committing Playwright/headless UI tests for the new import, update,
  onboarding, history, and routing flows.

## Success metrics

- Setup completion: percentage of users who add a destination, a streamer, and
  route at least one alert.
- Delivery: successful alerts per check; failed alerts retried successfully.
- Duplicate rate: zero duplicate posts for the same stream/destination under
  normal single-instance operation.
- Uptime: percentage of expected checks completed; Docker/service health.
- Support load: most common errors and setup drop-off points.
- Optional: GitHub stars/downloads are vanity metrics; prioritize successful
  community deployments.

## Risks and open decisions

1. **Twitch API stability.** Public GQL can change. Batched polling reduces
   request volume, but an official API/EventSub mode remains the long-term
   reliability answer; evaluate it for v3.0.
2. **EventSub complexity.** User OAuth, subscription limits, reconnect logic, and
   duplicate events may outweigh the benefits for unlimited channels.
3. **Bot-mode scope creep.** Live roles and Discord scheduled-event sync require
   a bot. Keep those optional and separate from the webhook core; public
   schedule reminders remain plain webhook messages.
4. **Webhook secret storage.** Encrypted at rest; keep the settings folder
   private and use redacted backups for support.
5. **Installer and signing costs.** Budget for a Windows code-signing
   certificate and macOS notarization. Checksum-verified auto-update and optional
   Ed25519 manifest signing are available without paid certificates.
6. **Hosted service temptation.** A cloud option would improve uptime but
   changes the privacy/ops model. Prefer Docker/self-host first.

## Definition of done for a release

- Unit tests and UI smoke tests pass.
- Windows, Linux, and macOS builds pass in CI.
- Release artifacts and checksums are uploaded.
- `update-manifest.json` is published and its checksums match the uploaded
  assets; if Ed25519 signing is configured, the signature verifies.
- README and changelog are updated.
- Upgrade path from the previous version is tested.
- No real webhook URLs, tokens, or secrets are committed.
- Delivery history and diagnostics contain no webhook URLs or tokens.
- Known limitations are documented.
