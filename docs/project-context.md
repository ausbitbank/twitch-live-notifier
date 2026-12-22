# Project context for a clean session

This file is the hand-off brief for a new agent/session with no prior chat
context.

## Repository

- **Local path:** `/home/a/coding/twitch-live-notifier`
- **GitHub:** <https://github.com/ausbitbank/twitch-live-notifier>
- **Current version:** 2.8.0 (config schema version 5)
- **Current release:** <https://github.com/ausbitbank/twitch-live-notifier/releases/tag/v2.8.0>
- **Next focus:** v2.8.0 follow-up fixes; free OSS signing application
  (SignPath Foundation/OSSign); signed installer rollout.
- **Branch:** `main`
- **License:** MIT

## What the product is

A cross-platform local app that monitors Twitch channels and posts rich alerts
to labelled Discord webhooks.

Core promises:

- No Discord bot, Twitch OAuth, or Twitch API registration required for alerts.
  Follows can be imported with a browser-session bookmarklet or a pasted list;
  the optional device-code sign-in is a fallback.
- Multiple streamers and multiple labelled Discord destinations.
- Per-destination message templates with placeholders and a live Discord preview.
- Per-route template overrides, per-game template variants (route > variant >
  destination), conditional fallbacks, custom fields, field ordering, and
  preflight template lint in previews.
- Once-per-stream, per-destination dedupe that survives restarts.
- Stored live message IDs so live messages can be edited and cleaned up on
  stream end, including per-stream forum threads via `thread_name`, VOD backfill,
  and auto-expiry.
- Optional per-streamer Discord ping using `{discord_mention}`, per-destination
  role pings using `{role_mentions}`, and mention rules (`always`,
  `first_of_day`, `none` with optional games and cooldown).
- Per-destination webhook name/avatar overrides, thread targets, and link buttons.
- Per-destination `update_on_change` edits and one-per-stream viewer milestone
  messages, neither of which pings.
- Game/title/viewer filters layered with per-route filters, quiet hours, allowed
  days, cooldowns, delays, and going-live-soon reminders from Twitch's public
  schedule.
- Adaptive polling (30-second live / 45-second recent / configured idle),
  suspend/resume wake detection, optional missed-stream catch-up, and an optional
  ops-alert watchdog with health fields.
- Search, bulk management with route-loss dry-run plans, streamer groups, and a
  streamer × destination routing matrix.
- Encrypted webhook URLs at rest, redacted backups, passphrase-encrypted
  export/import, automatic encrypted snapshots, undo for destructive changes,
  and an optional dashboard token.
- Dashboard SSE invalidation, Prometheus metrics, optional HTTPS/trusted-proxy
  support, and native service install/uninstall/status commands.
- Local-first privacy: dashboard and settings run on `127.0.0.1`.
- Windows tray app; Linux/macOS dashboard mode (`--serve`).
- Docker/self-host mode with `/healthz` and multi-arch images.
- Release packaging for Windows, macOS, Linux, and Docker, with checksum-verified
  in-app auto-update (and optional Ed25519 manifest signing).
- Persisted delivery history, redacted diagnostics, and `--doctor`.

## Stack

- **Go 1.27+**, standard library only.
- Embedded HTML/CSS/JS dashboard via `go:embed web`.
- Native Win32 tray/message box code for Windows.
- Browser dashboard and HTTP API for all platforms.
- JSON config in the per-user config directory (or `/data` in Docker).
- Windows resources (icon/version/manifest) from `rsrc_windows_amd64.syso`.

## Architecture map

| File | Responsibility |
| --- | --- |
| `main.go` | CLI parsing, mode dispatch, usage, `--check`, `--serve`, `--background`, `--healthcheck`, TLS/proxy flags, service commands |
| `app.go` | App state, lifecycle, adaptive monitor loop, check lifecycle, persistence, activity |
| `app_state.go` | Read-only config/state snapshots and channel status mapping |
| `app_settings.go` | Settings mutation, pause/resume, poll interval, monitor wake |
| `route_settings.go` | Destination/route override resolution and route > game variant > destination template precedence |
| `delivery_tiers.go` | Mention-rule checks, viewer milestone posts, ended-message cleanup/backfill/expiry |
| `template_lint.go` | Template and destination preflight lint checks |
| `config_templates.go` | Default live, ended, and reminder templates; cleanup normalization |
| `config_new_normalize.go` | Normalizers for language, trusted proxies, groups, variants, mention rules, milestones, reminders, ended records |
| `app_check.go` | Twitch check continuation, delivery lifecycle, cleanup, live-message edits |
| `app_config.go` | Channel and webhook mutations and validation |
| `app_delivery.go` | Destination bookkeeping, rate-limit windows, webhook health, delivery failures |
| `app_preview.go` | Preview, test webhook, sample delivery |
| `config.go` | Config types, defaults, migration, load/save |
| `config_normalize.go` | Config and template normalization, defaults, clones |
| `config_validate.go` | Login, webhook URL, role, button, thread and cleanup validation |
| `config_export.go` | Backup export/import and export filename |
| `internal/secret/` | Secret store, AES-GCM fallback, Keychain/libsecret, DPAPI |
| `internal/retry/` | Exponential backoff, jitter, Retry-After parsing, context sleeps |
| `internal/formatutil/` | Shared display formatting helpers |
| `secret_config.go` | Resolve/encrypt config secrets |
| `twitch_oauth.go` | Device-code sign-in, Helix user/follows lookups |
| `twitch_batch.go` | Aliased Twitch GraphQL batching with bounded concurrency |
| `twitch_schedule.go` | Twitch public schedule lookup and per-destination going-live-soon reminders |
| `catchup.go` | Startup missed-stream catch-up notes/posts with 12-hour window and dedupe |
| `ops_alerts.go` | Optional ops-alert watchdog, cooldown, recovery messages, and heartbeat GET |
| `polling_policy.go` | Adaptive poll intervals, per-channel jitter, due-channel selection, wake-gap detection |
| `import.go` | Pasted-list import, dedupe, destination assignment, one-write channel creation |
| `twitch_import.go` | Twitch device-code sign-in, follows polling, selected-follow import, cancellation |
| `import_parse.go` | HTML/paste/JSON login parsing and normalization |
| `import_session.go` | Follow-import session views and cleanup |
| `server_import.go` | `POST /api/channels/import` and the no-login import endpoint |
| `server_bulk.go` | `POST /api/channels/bulk-action` and `POST /api/channels/bulk-plan` (dry run with route-loss warnings) |
| `groups.go` | Streamer group normalization, list/rename/delete routes, group filtering |
| `bulk_plan.go` | Bulk-action planning and route-loss / destructive-change warnings |
| `auth.go` | Optional dashboard token hashing and API middleware |
| `update.go` | Cached GitHub-release update check and status orchestration |
| `update_manifest.go` | Manifest/checksum parsing, asset selection, architecture matching |
| `update_manager.go` | Update job lifecycle, progress, restart orchestration |
| `update_archive.go` | Archive extraction and safe path validation |
| `update_fetch.go` | Download, checksum verification, preflight, install target detection |
| `update_apply*.go` | Platform-specific binary, AppImage, Windows helper, macOS bundle swap |
| `update_restart.go` | Restart-child wait and relaunch environment |
| `update_key.go` | Optional pinned Ed25519 manifest verification |
| `server_update.go` | `GET/POST /api/updates/install` |
| `history.go` | Persisted delivery-history log, filters, summaries, and CSV export (including reminder/milestone/catch-up/ops-alert kinds) |
| `diagnostics.go` | Redacted support bundle and `DiagnosticsJSON` |
| `server_history.go` | `/api/history` and `/api/diagnostics` |
| `backups.go` | Encrypted automatic snapshots under `config-backups/`, backup list/restore/delete, export/import routes |
| `backup_crypto.go` | AES-256-GCM envelopes, PBKDF2-HMAC-SHA256 (600,000 iterations), local backup key |
| `undo.go` | Revision tracking, 20-entry in-memory undo stack for destructive changes, `/api/undo` |
| `sse.go` | `GET /api/events` SSE revision broadcasts and heartbeat |
| `metrics.go` | `GET /api/metrics` Prometheus text exposition |
| `tls_server.go` | TLS cert/key validation, persisted self-signed ECDSA cert, trusted-proxy client IP resolution |
| `service_install.go` | Native service install/uninstall/status: systemd user unit, LaunchAgent, Windows scheduled task |
| `server_webhook_inspect.go` | Non-secret webhook metadata for onboarding labels |
| `filters.go` | Per-streamer filter normalization, validation, and evaluation |
| `health.go` | `/healthz` payload (including `last_wake_at`, `consecutive_check_failures`, `ops_alert_active`), monitor liveness rules, healthcheck CLI probe |
| `server.go` | Local HTTP server, embedded dashboard, security headers, listen/health/quit |
| `server_channels.go` | Channel routes and bulk/import handlers |
| `server_webhooks.go` | Webhook routes and test/preview handlers |
| `server_settings.go` | Settings, pause, check and preview routes |
| `server_config.go` | Config export/import, token, data-folder and quit routes |
| `templates.go` | Placeholders, fallback syntax, custom fields, route templates, validation, rendering |
| `discord_payload.go` | Discord payload assembly, links, allowed mentions |
| `twitch_view.go` | Twitch profile/stream to view-model mapping |
| `format.go` | Shared display formatting helpers |
| `twitch.go` | Twitch public web GraphQL client with bounded retries |
| `discord.go` | Discord webhook POST, 429 handling, payload types, error classification |
| `discord_limiter.go` | Per-webhook proactive rate-limit buckets and deferral |
| `instance_lock.go` | Shared lock path resolution |
| `instance_lock_unix.go` | Advisory `flock` single-instance lock for Linux/macOS |
| `instance_lock_windows.go` | Named-mutex single-instance lock for Windows |
| `platform_windows.go` | Windows shell/file/startup/console helpers |
| `tray_windows.go` | Win32 tray icon, menu, hidden window, single-instance mutex |
| `platform_other.go` | Linux/macOS browser/folder/autostart stubs, desktop-mode error |
| `web/` | Embedded dashboard (`index.html`, `app.js`, `styles.css`, icon, mascot) plus the no-login follows helper/bookmarklet |
| `Dockerfile` | Multi-stage amd64/arm64 image with healthcheck |
| `docker-compose.yml` | Persistent volume, loopback port, timezone, restart policy |
| `winres/` | Icon PNGs and the Windows version/manifest template rendered per release |
| `docs/` | Screenshots, Docker/signing guides, competitive research, roadmap, this hand-off |
| `packaging/windows/` | Inno Setup script, installer/signing PowerShell |
| `packaging/macos/` | `.app` bundle, launcher, Info.plist, sign/notarize script |
| `packaging/linux/` | `.deb`, AppImage, desktop entry, systemd user service |
| `packaging/winget/` | winget manifest templates and renderer |
| `build.sh` | Cross-compile Windows from Linux/macOS |
| `build.ps1` | Windows PowerShell build |
| `build-linux.sh` | Native Linux dashboard binary |
| `build-macos.sh` | macOS dashboard binaries plus `.app` bundles |
| `tools/generate-resources.sh` | Regenerate icons, web artwork, `.syso` |
| `tools/render-winres.sh` | Render `winres/winres.json` for a release version |
| `tests/ui/` | Playwright dashboard smoke test and its Node entry point |

## Current runtime behavior

- On start, the app begins monitoring after ~1.5 seconds (unless paused).
- Default check interval: **120 seconds**; minimum 30 seconds. Adaptive lanes
  run every 30 seconds while any enabled streamer is live and every 45 seconds
  for 5 minutes after a stream goes offline; idle channels use the configured
  interval plus deterministic per-channel jitter.
- A wall-clock gap longer than twice the expected interval (suspend/resume)
  records `last_wake_at` and monitoring checks immediately.
- Checks all enabled streamers in aliased GraphQL batches (up to 20 logins per
  request, at most 3 requests in flight), then posts to each assigned
  destination sequentially to respect Discord rate limits.
- Twitch 5xx, 429, timeout, and network failures retry up to three times with
  jittered exponential backoff. `404`/API errors do not retry. Batched requests
  fall back to the single-channel path if Twitch rejects the batch shape.
- A destination stores `last_stream_id` and `last_posted_at`; matching stream IDs
  are skipped.
- A posted live alert also stores a `LiveMessage` record with the Discord message
  ID, original webhook URL, thread ID, stream ID, title/game, VOD URL, and last
  edit time.
- While a stream is live, `update_seconds` can edit the same message at a minimum
  60-second interval. Off leaves it untouched.
- `update_on_change` edits the same message as soon as the stored title/game
  snapshot changes; edits suppress mentions and never ping. Optional
  `viewer_milestones` post no-ping follow-ups once per stream after a known
  viewer baseline.
- On stream end, the per-destination cleanup mode can leave, delete, edit into an
  ended message, or post a separate ended message. Ended messages default to no
  pings.
- Cleanup edit/post modes can backfill `{vod}` once Twitch publishes it
  (`cleanup.backfill_vod`) and delete ended messages after
  `cleanup.expire_after_seconds`. Pending ended records are persisted and
  retried with bounded attempts.
- Cleanup/edit failures are logged and retried, but never block a future stream.
- `reminder_minutes` (5–720) checks Twitch's public schedule and posts a
  going-live-soon reminder once per schedule segment, respecting streamer and
  route filters; `reminder_template` defaults to a no-ping template using
  `{scheduled_start}` and `{starts_in}`.
- `catch_up_missed` (off/note/post) runs on startup after the first clean check:
  broadcasts started within the last 12 hours that were missed are noted or
  posted with pings suppressed, deduped with `last_seen_broadcast_id`.
- Optional `ops_alerts` posts stale-check (3× active interval), repeated-failure
  (threshold, default 3), and invalid-destination alerts to a Discord webhook,
  repeats at most every cooldown (default 30 minutes), and posts a recovery
  message; an optional `heartbeat_url` receives a GET after clean checks.
- Streamer groups are stored on `Channel.Groups` (max 10 labels, 24 runes each,
  case-insensitive dedupe); bulk actions accept `group_add`, `group_remove`, and
  `group_set`, and `POST /api/channels/bulk-plan` previews destructive actions
  and route-loss warnings.
- Config revision changes on destructive saves, puts an entry on the 20-deep
  in-memory undo stack, and broadcasts an SSE event on `GET /api/events`.
  `POST /api/undo` checks an optional revision and returns `409` when stale or
  unavailable.
- Automatic snapshots (max 10) live in `<settings folder>/config-backups/`,
  encrypted with a 0600 local `backup.key`; passphrase backup exports use
  AES-256-GCM with PBKDF2-HMAC-SHA256 (600,000 iterations, minimum 8-character
  passphrase).
- `GET /api/metrics` exposes Prometheus text metrics without URLs, titles,
  logins, or tokens.
- Manual **Check all** also respects dedupe.
- A new Twitch stream ID posts again.
- A failed Discord post does not record the stream ID, so it retries on the next
  check.
- Discord `429` honors `Retry-After`/`retry_after`. Short delays retry inline
  once; long delays persist a per-destination `retry_until` window and the route
  is skipped until it expires. Proactive `X-RateLimit-*` headers are honored.
- Rate-limited destinations do not record dedupe, so the alert is retried after
  the window. Destination cards and streamer routing rows show the rate-limit
  state.
- Scheduled and manual checks have a 15-minute timeout.
- Discord `401`/`403`/`404` marks the destination invalid and skips it until the
  URL changes or a test succeeds. Other destinations keep working.
- Config is saved after profile changes, successful posts, live edits, cleanup,
  and settings changes.
- Windows runs in the tray. Linux/macOS with no arguments (including the macOS
  `.app` bundle and Linux desktop launcher) start the dashboard and open the
  browser; `--serve` runs the dashboard in the foreground service mode.
- Optional streamer Discord ID renders `{discord_mention}` as `<@id>`.
- Optional destination role IDs render `{role_mentions}` as `<@&id>`.
- `allowed_mentions` always includes an explicit `parse` list; `users` and
  `roles` contain only configured IDs. `@everyone`/`@here` require an explicit
  per-destination opt-in.
- Per-destination webhook username/avatar, thread ID, `thread_name` per-stream
  forum thread, and up to five link buttons are applied to posts and previews.
- A route-level template override changes only that streamer→destination message;
  precedence is route template > game variant > destination template. Variants
  inherit destination mention toggles, and mention controls stay
  destination-wide.
- Webhook URLs are encrypted into `secrets.json` with DPAPI/Keychain/libsecret,
  or a 0600 `secret.key` fallback. Redacted backups omit URLs; with-secrets
  backups include them.
- An optional dashboard token protects `/api/*`; `/healthz` remains public.
- The app checks the latest GitHub release after startup and every 24 hours when
  enabled. Results are cached; Settings shows current/latest versions, release
  notes, and a download. When the install target is writable and the asset has a
  SHA-256 checksum, **Install update** downloads, verifies, swaps, and restarts.
  Windows stages a detached helper; macOS swaps the `.app` bundle; Docker and
  system packages show a guided/manual path.
- Update checks can be disabled in Settings; the app still works offline.
- Delivery outcomes (posts, edits, cleanup, skips, errors) are persisted in
  `delivery-history.json` (1,000 entries) and exposed in the History view, CSV
  export, and a 24-hour Overview summary.
- Settings theme accepts `dark`, `light`, or `system`; System follows the
  operating system appearance.
- `Settings.Language` accepts `en`, `de`, `es`, `fr`, `pt-BR`, or `ja`;
  `web/locales.js` translates the dashboard shell (nav, page titles/subtitles,
  topbar) and new settings/ops/backup labels, with English fallback for the
  rest.
- Optional HTTPS uses `--tls-cert` + `--tls-key`, or `--tls-self-signed` (ECDSA
  P-256 cert/key persisted 0600 under `<settings folder>/tls/`). With TLS on and
  no explicit URL, `--healthcheck` probes `https://` and accepts the local
  self-signed cert only in self-signed mode.
- `Settings.TrustedProxies` and `--trusted-proxies` (IPs/CIDRs) let only trusted
  direct peers supply `X-Forwarded-For`; the chain is walked right-to-left and
  the resolved client IP keys dashboard API auth throttling.
- `--install-service`, `--uninstall-service`, and `--service-status` manage the
  native service: hardened systemd user unit `twitch-live-notifier.service`
  (Linux), LaunchAgent `com.twitchlivenotifier` with logs under
  `<settings folder>/logs/` (macOS), or logon scheduled task "Twitch Live to
  Discord" (Windows).
  Diagnostics are redacted and available from Settings or `--doctor`.
- First-run onboarding tracks destination, streamer, routing, test/sample, and
  first-check steps in the dashboard.
- The sidebar pause button toggles scheduled monitoring without disabling manual
  checks.
- The routing matrix has per-row and per-column All/Clear controls that reuse
  the bulk channel-action endpoint.
- Import accepts a pasted list, saved HTML, JSON/CSV, or the no-login browser
  helper, up to 2,000 unique logins per request.
- Per-streamer filters evaluate game/title rules, minimum viewers, delay,
  quiet hours, allowed days, cooldown, and first-stream-of-day. Excludes win.
- Filtered streams still update live status and do not record dedupe.
- One instance per settings file. Unix uses `flock`; Windows uses the named
  mutex. Stale lock files do not block because the kernel releases the lock.
- `/healthz` is healthy while checks are current, unhealthy when stale, and
  healthy when monitoring is intentionally paused.

## Current endpoints/modes

- `GET /api/state` — full dashboard state, including `revision`,
  `undo_available`, and `undo_label`.
- `GET /healthz` — monitor health, last check, counts, `last_wake_at`,
  `consecutive_check_failures`, and `ops_alert_active`; HTTP 200/503.
- `POST /api/channels`, `PUT/DELETE /api/channels/{id}` (enabled, Discord ID,
  filters).
- `POST /api/channels/{id}/check`, `/sample`.
- `POST /api/channels/import` (pasted/file/helper list, up to 2,000, optional
  `webhook_ids`).
- `POST /api/channels/bulk-action` (enable/disable/delete/assign/unassign many
  channels).
- `GET /follows-helper` (local bookmarklet helper page; `/static/follows-*.js`
  assets).
- `POST /api/twitch/imports`, `GET /api/twitch/imports/{id}`,
  `POST /api/twitch/imports/{id}/import`, `DELETE /api/twitch/imports/{id}`
  (optional device-code follows import).
- `GET /api/history`, `DELETE /api/history` (delivery history).
- `GET /api/history/export` (filtered CSV export).
- `GET /api/diagnostics` (redacted support bundle).
- `PUT /api/channels/{id}/destinations` (routing).
- `PUT /api/channels/{id}/destinations/{webhookID}` (route overrides: template,
  filters, thread target/name, identity, buttons, cleanup; omitted fields stay
  unchanged, explicit clears use `null`/`clear`/`clear_filters`/`clear_cleanup`,
  empty strings clear text overrides, and `reset: true` clears all route
  overrides and cannot be combined with other changes).
- `POST /api/webhooks`, `PUT/DELETE /api/webhooks/{id}` (label, URL, roles,
  template, identity, thread, buttons, update interval, cleanup, enabled).
- `POST /api/webhooks/{id}/test`, `POST /api/webhooks/test` (saved or draft URL,
  identity, and thread).
- `POST /api/webhooks/inspect` (non-secret webhook metadata for label
  suggestions).
- `POST /api/preview` (template, channel, label, role IDs, identity, buttons,
  ended preview).
- `GET /api/config/export` (redacted by default, `?secrets=1` for full).
- `POST /api/config/import` (restore backup).
- `POST /api/backup/export`, `POST /api/backup/import`
  (passphrase-encrypted backup export/import).
- `GET /api/backups`, `POST /api/backups/{name}/restore`,
  `DELETE /api/backups/{name}` (automatic encrypted snapshots).
- `POST /api/undo` (undo the last destructive change; optional `revision`).
- `GET /api/events` (SSE `hello` + revision broadcasts + 20-second heartbeat).
- `GET /api/metrics` (Prometheus text exposition).
- `GET /api/groups`, `POST /api/groups/rename`, `POST /api/groups/delete`.
- `POST /api/channels/bulk-plan` (dry-run bulk action with route-loss warnings).
- `PUT /api/dashboard-token` (set or clear the optional API token).
- `GET /api/updates` (cached status + install job), `POST /api/updates/check`
  (manual check), `POST/GET /api/updates/install` (start/poll install).
- `POST /api/check`, `PUT /api/settings`, `/api/open-data-folder`, `/api/quit`.
- `POST /api/pause` (toggle scheduled checks; manual checks still work).
- Browser dashboard at `http://127.0.0.1:8787/` (falls back to the next port),
  or `https://` when TLS flags are set. `--listen` binds an explicit address;
  Docker uses `0.0.0.0:8787` internally.

## Settings locations

- **Windows:** `%APPDATA%\TwitchLiveNotifier\config.json`
- **Linux:** `~/.config/TwitchLiveNotifier/config.json`
- **macOS:** `~/Library/Application Support/TwitchLiveNotifier/config.json`
- **Docker:** `/data/config.json` in the `twitch-live-data` volume

The same folder also contains `secrets.json` (encrypted webhook URLs),
`delivery-history.json` (bounded delivery outcomes, no secrets), and, when no OS
keyring is available, `secret.key` (the fallback 0600 AES key). Automatic
encrypted snapshots live in `config-backups/` with their 0600 `backup.key`; the
optional self-signed cert/key live under `tls/`; macOS service logs live under
`logs/`. Back up the whole folder or use the with-secrets export, and protect
`config-backups/` and `backup.key` like secrets.

## Commands

```bash
# Tests and static checks
go test ./...
go vet ./...
GOOS=windows GOARCH=amd64 go vet ./...
go test -race ./...

# Dashboard UI smoke test (dev only)
npm ci
npx playwright install chromium
npm run test:ui

# Builds
./build.sh          # Windows exe into dist/
./build-linux.sh    # Linux dashboard binary
./build-macos.sh    # macOS Intel + Apple Silicon binaries and .app bundles
docker build -t twitch-live-notifier .
docker compose up -d --build

# Packages
./packaging/linux/build-deb.sh <version>
APPIMAGETOOL=/path/to/appimagetool ./packaging/linux/build-appimage.sh <version>
./packaging/macos/build-app.sh <version> <amd64|arm64>
./packaging/windows/build-installer.ps1 -Version <version>   # on Windows
./packaging/winget/render.sh <version> <installer.exe>
```

Local artifacts are written under `dist/` and are ignored by Git.

Run the dashboard without the tray:

```bash
./dist/TwitchLiveNotifier-linux-amd64 --serve
```

Windows CLI:

```text
TwitchLiveNotifier.exe
TwitchLiveNotifier.exe --background
TwitchLiveNotifier.exe --check
TwitchLiveNotifier.exe --serve
TwitchLiveNotifier.exe --healthcheck
TwitchLiveNotifier.exe --doctor
TwitchLiveNotifier.exe --install-service
TwitchLiveNotifier.exe --uninstall-service
TwitchLiveNotifier.exe --service-status
```

## Release flow

- Main branch is pushed to GitHub.
- Tags matching `v*` trigger `.github/workflows/release.yml`.
- Release workflow:
  - runs tests,
  - installs `go-winres`,
  - renders `winres/winres.json` for the tag and optionally injects
    `TWITCH_LIVE_CLIENT_ID` from a repository variable into binaries and Docker,
  - builds Windows, Linux amd64/arm64, and macOS binaries,
  - builds Linux `.deb` and AppImage packages,
  - builds macOS `.app` bundles,
  - creates Windows ZIP, Linux amd64/arm64 tar.gz, macOS tar.gz, and
    `SHA256SUMS.txt`,
  - uploads raw binaries, packages, archives, and checksums,
  - builds the Windows installer, winget manifests, and signed Windows artifacts
    on a Windows runner,
  - optionally signs/notarizes macOS artifacts when secrets are configured,
  - builds and pushes `linux/amd64` + `linux/arm64` images to GHCR,
  - generates `update-manifest.json` for self-update and optionally signs it
    when `UPDATE_SIGNING_KEY` is configured.
- Current tag: `v2.8.0` (config schema version 5).

## Known constraints

- Polling is every 2 minutes by default while idle and adapts to 30 seconds live
  and 45 seconds for 5 minutes after going offline, with idle jitter; very short
  streams can still be missed, and wake detection only reacts after the app
  resumes.
- Twitch checks use the public web GraphQL endpoint, not the official API.
- No live-role automation, Discord scheduled-event sync, or Twitch Teams yet.
  Going-live-soon reminders read Twitch's public schedule and post Discord
  messages; they do not create or manage Discord events.
- Windows has the native tray. Linux/macOS have no native tray.
- All platforms prevent multiple instances per settings file.
- Webhook URLs are encrypted at rest where a keyring is available. Without a
  keyring, the fallback key file is only as private as the settings folder.
- Windows and macOS artifacts are unsigned unless signing is configured. Free
  Windows signing is possible via SignPath Foundation or OSSign for eligible OSS;
  macOS Developer ID signing requires a paid Apple Developer Program membership.
  A free Homebrew/source-build path for macOS is included.
- Auto-update verifies the release SHA-256 checksum. Optional Ed25519 manifest
  signing is supported when `updateSigningPublicKeyHex` is pinned and
  `UPDATE_SIGNING_KEY` is configured in release. Windows Authenticode and macOS
  notarization remain separate.
- The dashboard has no authentication by default. It can be protected with an
  optional dashboard token, but it should still stay on loopback or behind an
  authenticating reverse proxy when exposed.
- `--trusted-proxies` only affects client-IP resolution for API authentication
  throttling; it does not bypass authentication.
- `--tls-self-signed` is for local HTTPS and browsers will warn; it is unrelated
  to release code signing. `--tls-cert`/`--tls-key` require both flags and
  conflict with `--tls-self-signed`.
- Undo keeps up to 20 destructive changes in memory only; automatic snapshots
  are the restart-safe path. Snapshots and with-secrets exports contain webhook
  URLs and must be protected like passwords.
- `Settings.Language` validates and stores `en`, `de`, `es`, `fr`, `pt-BR`, or
  `ja`; dashboard translation is intentionally partial (`web/locales.js`
  covers the shell and new labels, older body text stays English).
- Native service install is supported on Linux (systemd user), macOS
  (LaunchAgent), and Windows (logon scheduled task), and records the current
  executable and `--config` path.
- No official Twitch API/EventSub mode.
- Stream lifecycle, identity/threads, route templates, and secret storage
  shipped in v2.3. Installers/packages, update checks, and rate-limit hardening
  shipped in v2.4. No-login import, batched polling, verified auto-update,
  bulk routing, onboarding, and delivery diagnostics shipped in v2.5.
  Dashboard insights, CSV history export, message presets, richer previews,
  quick pause/resume, matrix All/Clear controls, and UI smoke tests shipped in
  v2.6.
- Adaptive polling, wake detection, schedule reminders, missed-stream catch-up,
  ops alerts, groups, encrypted automatic snapshots, passphrase backups, undo,
  SSE, Prometheus metrics, mention rules, per-game variants, template lint,
  milestones, `update_on_change`, VOD backfill/expiry, HTTPS/trusted proxies,
  and native service install shipped in v2.8.0.

## Do not regress

- Core operation must not require a Discord bot or Twitch login.
- The no-login follows import must stay local: no Twitch token to the app, no
  backend, no relay. Paste/file import must keep working without the helper.
- Multi-destination routing and per-destination templates must remain.
- Dedupe must remain per stream/per destination and survive restarts.
- Stored message IDs must keep edits/cleanup targeting the original post, and a
  cleanup failure must never block the next stream.
- Route template precedence must remain route > game variant > destination, and
  variants/routes/catch-up/reminders/milestones/edits must never widen pings.
- Catch-up, launch reminders, and ops alerts must not duplicate posts across
  restarts; catch-up must show its offline reason without losing cleanup dedupe.
- SSE events must stay revision+reason only, and metrics must stay bounded to
  counts/kind/level series with no URLs, titles, logins, or tokens.
- Automatic snapshots and passphrase backups must stay encrypted, keep 0600 key
  file permissions, and never expose secrets in diagnostics or history.
- Native service install must remain explicit, one action at a time, and use the
  current executable and config path.
- Batched polling must preserve the per-stream/per-destination dedupe and routing
  semantics of the single-channel path.
- Auto-update must verify the checksum before swapping and must not touch a
  non-writable/system-managed install without a clear manual path.
- Diagnostics and delivery history must never include webhook URLs, tokens,
  secret IDs, or raw config secrets.
- `@everyone` and role mentions must remain blocked unless explicitly enabled.
- The dashboard must remain local-only by default.
- Windows/Linux/macOS builds must keep passing CI.
- Do not commit `dist/`, config files, real webhook URLs, or secrets.

## Read next

1. [Competitive research](competitive-research.md)
2. [Roadmap](roadmap.md)
3. [Twitch follows import](twitch-import.md)
4. [Verified auto-update](auto-update.md)
5. [Delivery history and diagnostics](diagnostics.md)
6. [Docker and self-hosting](docker.md)
7. [README](../README.md)

## Fresh session start prompt

```text
We are continuing work on Twitch Live to Discord at
/home/a/coding/twitch-live-notifier. Read README.md, docs/project-context.md,
docs/competitive-research.md, docs/roadmap.md, docs/twitch-import.md,
docs/auto-update.md, and docs/diagnostics.md first. The current release is
v2.8.0 on main (config schema version 5).

Next focus: v2.8.0 follow-up fixes, then the free OSS signing application
(SignPath Foundation or OSSign) and signed installer rollout. Keep unsigned
builds and checks passing while signing credentials are absent.

Before coding, restate the acceptance criteria and make a short implementation
plan. Preserve the core behavior: no bot/OAuth required, no-login follows import
without a token/backend, multi-streamer and multi-destination routing,
per-destination templates and live preview, persisted per-stream/per-destination
dedupe, verified auto-update, scoped mentions, filters/quiet hours, and blocked
@everyone/roles unless explicitly configured. Preserve route/template
precedence, no-ping behavior for cleanup/reminders/catch-up/milestones/edits,
dedupe, and secret redaction.

Implement one slice at a time. Add/update tests, run go test ./..., go vet for
Linux/Windows/macOS, and race tests. Run UI smoke tests where relevant. Update
README, CHANGELOG, and docs. Commit and push to main. Tag and release only after
all checks and published assets are verified.
```
