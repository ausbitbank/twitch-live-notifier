# Changelog

## 2.8.0 - 2026-12-22

### Added

- Per-destination mention rules: `always`, `first_of_day`, or `none`, with an
  optional game allowlist and cooldown between pings.
- Per-game template variants per destination; precedence is route template,
  game variant, then destination template. Variants inherit the base mention
  toggles.
- Per-stream Discord forum threads via `thread_name` on a destination or route.
  The resulting thread ID is stored on the live message so later edits and
  cleanup stay in that thread.
- Template preflight checks for invalid colours, unknown placeholders, empty
  content, Discord length limits, field limits, and mention warnings, including
  route overrides, game variants, and cleanup templates. Issues appear in the
  preview payload.
- Optional viewer milestone messages (`viewer_milestones`) sent once per stream
  without pings after the starting viewer baseline is known.
- Per-destination `update_on_change` edits the live message as soon as the
  title or game changes instead of waiting for the update interval. Edits never
  ping.
- Optional going-live-soon reminders from Twitch's public schedule with
  per-destination `reminder_minutes` (5–720) and `reminder_template`. Each
  schedule segment is reminded once.
- Missed-stream catch-up at startup (`catch_up_missed`: off, note, or post) for
  broadcasts started in the last 12 hours, deduped with the last seen broadcast
  ID, pings suppressed, and route filters respected.
- Optional ops-alert watchdog (`ops_alerts`) that posts stale-check, repeated
  failure, and invalid-destination alerts to a Discord webhook, with a cooldown,
  recovery messages, and an optional heartbeat GET URL. `/healthz` adds
  `last_wake_at`, `consecutive_check_failures`, and `ops_alert_active`.
- Adaptive polling: 30 seconds while any enabled streamer is live, 45 seconds
  for 5 minutes after going offline, and the configured interval with
  deterministic per-channel jitter otherwise. Suspend/resume gaps record a wake
  and check immediately.
- VOD backfill and auto-expiry for ended messages (`cleanup.backfill_vod`,
  `cleanup.expire_after_seconds`): ended messages can be updated with `{vod}`
  once Twitch publishes it, or deleted after a delay.
- Streamer groups: up to 10 labels per streamer, group rename/delete, and bulk
  `group_add`, `group_remove`, and `group_set` actions. `POST
  /api/channels/bulk-plan` previews bulk actions with route-loss warnings.
- Encrypted automatic config snapshots and passphrase-encrypted backup
  export/import: `POST /api/backup/export`, `POST /api/backup/import`, `GET
  /api/backups`, `POST /api/backups/{name}/restore`, and `DELETE
  /api/backups/{name}`. Automatic snapshots use AES-256-GCM with a local key
  file (at most 10 kept); passphrase backups use PBKDF2-HMAC-SHA256 with 600,000
  iterations.
- Undo for destructive changes (removed streamers, destinations, routes,
  changed filters or settings). State exposes `revision`, `undo_available`, and
  `undo_label`; `POST /api/undo` accepts an optional revision and rejects stale
  or unavailable undo with `409`.
- Dashboard invalidation stream `GET /api/events` (SSE) with a revision hello
  event and heartbeat, plus Prometheus metrics at `GET /api/metrics`.
- HTTPS flags `--tls-cert`/`--tls-key` or `--tls-self-signed` (persisted local
  ECDSA certificate under the settings folder's `tls/` directory) and
  `--trusted-proxies` for right-to-left `X-Forwarded-For` client detection for
  API auth throttling.
- Native service commands `--install-service`, `--uninstall-service`, and
  `--service-status` for a systemd user unit (Linux), LaunchAgent (macOS), or
  logon scheduled task (Windows).
- Settings `language` preference accepts `en`, `de`, `es`, `fr`, `pt-BR`, and
  `ja`; `trusted_proxies` stores trusted proxy IPs/CIDRs.
- Destructive dashboard actions ask for confirmation, and bulk edits show
  route-loss warnings before applying.

### Changed

- Config schema is now version 5; older configs are normalized and upgraded on
  load.
- Per-route overrides now include template, thread target/name, identity,
  buttons, cleanup, and filters, layered over destination defaults; template
  precedence is route > game variant > destination.
- Per-route filters are evaluated after streamer filters and skip only that
  route, recording a filtered delivery outcome while other routes continue.
- Catch-up posts, reminders, viewer milestones, `update_on_change` edits, and
  ended-message cleanup never ping.
- `/healthz` includes `last_wake_at`, `consecutive_check_failures`, and
  `ops_alert_active` when set.

## 2.7.1 - 2026-12-12

### API

- Unmatched `/api/` routes now answer `404` with a JSON `error` body instead of
  serving the dashboard HTML, so a typo or a removed endpoint no longer reads as
  success to API clients.

### Docs

- Added a **Try it in your browser** link that boots the latest stable arm64
  release in a throwaway Linux VM at [pc.ausbit.dev](https://pc.ausbit.dev). The
  link follows `releases/latest` and the fixed `TwitchLiveNotifier-linux-arm64`
  asset name, so it never pins a version, and the same block is prepended to
  generated release notes.

## 2.7.0 - 2026-12-12

### Dashboard

- The routing matrix keeps its scroll position when the dashboard refreshes, so
  a long streamer list no longer jumps back to the top every few seconds.
- Bulk routing responses now use a named, typed contract and persistence errors
  are classified consistently across the API.

### Security

- A dashboard exposed on a non-loopback address now generates and requires a
  random access token instead of running unprotected.
- Authentication throttling keys and check-trigger paths were tightened.

### Reliability

- Check runs are sealed once complete, preventing duplicate results from
  overlapping checks.
- Destination cleanup is shared between delete and bulk paths, and no-op
  destination writes are skipped.
- Fixed a Windows build break introduced during the module split and moved the
  Windows secret-protector test into the extracted package.
- The Docker build now copies the extracted `internal/` packages, so release
  images build correctly.

### Under the hood

- Split app, server, update, import, secret, retry, and formatting seams into
  focused modules and packages.
- Added focused tests for the new modules plus Windows instance-lock and secret
  crypto coverage.
- Made platform-specific secret and update-helper tests run correctly on
  Windows and Unix hosts.

## 2.6.1 - 2026-12-08

### UX and native controls

- Fixed unreadable dropdown menus on Windows by giving selects an explicit dark
  or light popup background, text color, selected-option color, and native
  `color-scheme`.
- Added a custom theme-aware select arrow and consistent disabled states.
- Themed scrollbars, text selection, autofill, search clear buttons, and time
  picker icons for dark mode.
- Added a skip-to-content link, mobile-safe 16px form controls, reduced-motion
  support, and navigation tooltips when the sidebar collapses to icons.
- Added a Monitoring health card to Settings with last/next check, live count,
  errors, and quick actions.
- Prevented the sidebar monitor card from overflowing the icon rail on mobile.

## 2.6.0 - 2026-12-08

### Usability

- Settings now offers the documented 30-second check interval, and intervals
  under a minute are labelled in seconds.
- The data folder button is available on Linux and macOS, not only Windows.
- Webhook testing now uses the URL, identity, and thread currently in the
  destination editor, so a destination can be tested before it is saved.
- Added a **Last 24 hours** delivery insights card on the Overview with posts,
  success rate, skips, errors, and the top streamer/destination.
- Added CSV export for the currently filtered delivery history, plus
  destination filtering and incremental **Load more**.
- Added **All**/**Clear** controls to the routing matrix for quickly routing or
  unrouting a whole destination column or streamer row.
- Added a quick pause/resume button to the sidebar.
- Live cards now include the Twitch thumbnail with a viewer overlay.
- The sidebar version highlights when an update is available.
- Added **Hype**, **Minimal**, and **Cozy** destination presets.
- The Discord preview now renders underline, strikethrough, spoilers, inline
  code, and fenced code blocks.
- Added a System theme option that follows the operating system appearance.
- Update cards can show the latest release notes inline before installing.
- Added a Duplicate action directly on destination cards.
- Modal dialogs now expose proper dialog semantics, trap keyboard focus, restore
  focus to the opener, warn before discarding unsaved edits, and announce
  status/toast changes to assistive technology.
- Added visible keyboard focus rings for links, buttons, inputs, selects,
  textareas, and switches. Navigation marks the active page with `aria-current`.
- Add-streamer, webhook-test, and sample requests honor dashboard request
  cancellation with bounded server timeouts.
- The sidebar no longer mentions a tray on platforms that do not have one.
- Added a committed Playwright dashboard smoke test and CI job.

### Documentation and build hygiene

- Build scripts derive their default version from `version.go`, and
  `build-macos.sh` reports the actual binary path.
- Windows resource versions are rendered from the release tag, eliminating a
  manual `winres.json` bump.
- Release binaries and Docker images can include an optional public
  `TWITCH_LIVE_CLIENT_ID` from a repository variable.
- Clarified verified auto-update, the follows-import client ID requirement,
  Docker image publication, and the full HTTP API list.
- Updated Windows resource metadata and packaging examples for 2.5.0.

## 2.5.0 - 2026-11-26

### Streamer import without a Twitch sign-in

- Added a local **Export follows** bookmarklet/helper that reads your existing
  Twitch following page in your browser and copies the channel list. The app
  never receives a Twitch token, and there is no backend or relay. See
  [docs/twitch-import.md](docs/twitch-import.md).
- Added **Paste a list** and file import (`.txt`, `.csv`, `.json`, saved
  `.html`) with a 2,000-channel limit, batched Twitch validation, already-added
  detection, and optional destination assignment.
- Kept the optional device-code Twitch sign-in as a fallback when a public
  client ID is configured. Tokens remain memory-only.
- Raised the legacy bulk-add limit from 100 to 2,000 and made validation batched
  instead of one request per channel.

### Scale and reliability

- Twitch checks now use aliased GraphQL batches (up to 20 logins per request,
  bounded concurrency) instead of one request per streamer. Hundreds of
  streamers fit inside the normal poll window.
- Bulk import and bulk validation share the same batched path.
- Added retry/backoff and rate-limit handling to batched requests, with a
  single-channel fallback for endpoints that reject the batch shape.

### Verified auto-update

- Added an in-app installer that downloads the correct OS/architecture asset,
  verifies its SHA-256 checksum, preflights the new binary, swaps it in, and
  restarts. The previous binary or bundle is retained for rollback.
- Added `update-manifest.json` generation to the release workflow, plus optional
  Ed25519 manifest signing when `UPDATE_SIGNING_KEY` is configured.
- Added Windows, Linux raw/AppImage, macOS bundle, `.deb`/system-package, and
  Docker update paths. Non-writable or system-managed installs show a clear
  manual-download fallback.
- Added update progress, restart status, and automatic dashboard reconnection.
- Windows uses a detached helper instead of renaming the running `.exe`.
- See [docs/auto-update.md](docs/auto-update.md).

### Streamer management at scale

- Added search, status filters, sorting, multi-select, and bulk enable, disable,
  delete, assign, and unassign actions.
- Added a streamer × destination routing matrix with sticky headers and
  responsive horizontal scrolling.
- Imported streamers can be assigned to destinations during import.

### Onboarding and operations

- Added a first-run setup checklist covering destination, streamer, routing,
  test/sample, and the first check. It can be dismissed per version.
- Pasting a Discord webhook URL can now suggest a destination label from
  Discord's webhook metadata.
- Added a persisted **History** view for posts, edits, cleanup, skips, and
  errors, with filters, Discord message links, and a clear action.
- Added redacted diagnostics via **Copy diagnostics**, **Download diagnostics**,
  `GET /api/diagnostics`, and `--doctor`. Webhook URLs, tokens, and secret IDs
  are never included.
- Added clearer empty states and next-step actions throughout the dashboard.

### Documentation

- Added [docs/twitch-import.md](docs/twitch-import.md),
  [docs/auto-update.md](docs/auto-update.md), and
  [docs/diagnostics.md](docs/diagnostics.md).
- Updated README, roadmap, project context, Docker guide, and release notes.

## 2.4.0 - 2026-11-16

### Packaging

- Added a per-user Inno Setup Windows installer with Start Menu and optional
  desktop shortcuts. Upgrades preserve `%APPDATA%\TwitchLiveNotifier`.
- Added optional Windows code-signing hooks for the executable and installer.
- Added winget manifest templates, a render script, and a release-time winget zip.
- Added macOS `.app` bundles for Intel and Apple Silicon plus optional signing
  and notarization hooks.
- Added Linux `.deb` and AppImage packages, a desktop entry, icon, and systemd
  user service.

### Updates

- Added a cached GitHub-release update check with version comparison, download
  link, release-notes link, and a Settings card.
- Added a Settings toggle to disable outbound update checks.
- The app reports its version and update status but does not silently replace its
  own binary.

### Rate limits

- Persisted a per-destination `retry_until` window after Discord `429`s, so a
  rate-limited destination is skipped until Discord's window expires instead of
  being retried every check.
- Long `429` windows no longer hold a check open; they are deferred and retried
  on a later check.
- Added proactive `X-RateLimit-Remaining` / `X-RateLimit-Reset-After` handling
  and a per-webhook in-memory limiter.
- Added jittered fallback delays when Discord does not provide a retry delay.
- Added a 15-minute hard timeout for scheduled and manual checks.
- Destination cards and streamer routing rows show when a webhook is rate
  limited.

## 2.3.0 - 2026-11-16

### Stream lifecycle

- Each streamer→destination route now stores the Discord message ID, original
  webhook URL, and thread ID, so later edits and cleanup target the same post.
- Added per-destination stream-end behavior: leave the message, delete it, edit
  it into an ended message, or post a separate ended message.
- Ended messages support last title/game, the `{vod}` placeholder, and their own
  template, with pings off by default.
- Live messages can be edited while a stream is live at a configurable interval
  (minimum 60 seconds). Turning updates off leaves the original post untouched.
- Cleanup and edit failures are logged and retried safely; they never block the
  next stream.
- Existing `last_stream_id` / `last_posted_at` dedupe still survives restarts.

### Destination identity and targets

- Added per-destination webhook name and avatar overrides.
- Added an optional thread ID for posting into an existing Discord thread or
  forum post.
- Added up to five link buttons per destination, with placeholders in labels and
  URLs.

### Template power

- Added an optional template override for each streamer→destination route.
- Added conditional fallbacks such as `{game|Just Chatting}`.
- Added custom embed fields and a configurable field order.
- Added template import/export and destination duplication.

### Secret storage and config UX

- Webhook URLs are encrypted at rest using DPAPI on Windows, Keychain on macOS,
  and libsecret on Linux when available. A private 0600 key file is used as the
  fallback when no keyring is available.
- Added redacted-by-default config export, an explicit with-secrets export, and
  restore from backup in Settings.
- Added an optional dashboard token for API access when the dashboard is exposed
  beyond loopback. `/healthz` remains available for Docker.
- Added a friendly warning when a redacted backup is restored and the webhook URL
  needs to be re-entered.

### Upgrade notes

- The config schema is now version 4. Version 3 configs load automatically;
  new lifecycle, identity, and template fields default to off/empty.
- Webhook URLs move into `secrets.json` (plus `secret.key` when using the
  fallback) next to `config.json`. Back up the whole settings folder, or use the
  with-secrets export if you need to move a configuration to another machine.
- A redacted export intentionally contains no webhook URLs. Re-enter them on the
  Destinations page after restoring it.
- Backups never include the dashboard token. Set it again after restoring if you
  still need API protection.

## 2.2.0 - 2026-11-16

### Self-hosting and health

- Added a multi-stage Dockerfile and `docker-compose.yml` with a persistent
  config volume, non-root user, and built-in healthcheck.
- Added `GET /healthz` with monitor status, uptime, last-check age, pause state,
  streamer/live/destination counts, and the latest error.
- Added `--listen`, `--healthcheck`, and `--healthcheck-url` CLI options.
- Release tags now publish `linux/amd64` and `linux/arm64` images to GHCR.
- Added `docs/docker.md` for VPS, NAS, Raspberry Pi, backups, updates, timezone,
  and public-access safety.

### Reliability

- Twitch checks retry 5xx, 429, and timeout failures with bounded, jittered
  exponential backoff.
- Discord 429 responses honor `Retry-After` / `retry_after` and retry once.
- Discord `401`, `403`, and `404` responses mark a destination invalid instead
  of retrying forever.
- Destinations now store last success, last error, failure count, and invalid
  state. The dashboard shows failures and offers a retry/test action.
- Failed posts still do not record `last_stream_id`, so the next check retries.
- Added a cross-platform single-instance lock. A second `--serve` opens the
  existing dashboard; `--check` skips while another instance is running.

### Mention controls

- Added up to ten role IDs per destination and the `{role_mentions}` placeholder.
- Added streamer and role ping toggles plus a per-destination
  `@everyone`/`@here` opt-in with confirmation.
- `allowed_mentions` now always sends an explicit `parse` list and scopes
  `roles`/`users` to configured IDs only.
- The live preview lists exactly what will ping and warns about blocked or
  missing mentions.

### Notification filters

- Added per-streamer game/category include and exclude rules.
- Added title keyword include and exclude rules. Excludes always win.
- Added minimum viewers, alert delay, cooldown, and first-stream-of-the-day.
- Added quiet hours and allowed weekdays, evaluated in local time.
- Filtered streams still update live status and keep dedupe intact.
- Streamer cards show filter chips, a **Not posting** reason, and a filter
  editor.

### Upgrade notes

- The config schema is now version 3. Existing version 2 configs load
  automatically; new filters default to off.
- Docker users should set `TZ` if quiet hours should use a non-UTC timezone.

## 2.1.0 - 2026-11-15

- Added an optional Discord user ID to each streamer.
- Added the `{discord_mention}` template placeholder.
- Discord payloads now allow only the configured streamer mention while still
  blocking `@everyone` and role mentions.
- Added a Discord ping editor and preview guidance on the Streamers page.

## 2.0.0 - 2026-11-15

- New dark dashboard hosted by the app and opened in the browser.
- Unlimited Twitch streamers and labelled Discord webhook destinations.
- Per-streamer destination routing.
- Per-destination message templates with placeholders and a live Discord preview.
- Background monitoring from the system tray with once-per-stream deduplication.
- Test webhook, send-last-stream sample, pause/resume, and check-now actions.
- Start with Windows, configurable check interval, dark/light theme.
- New mascot artwork, app icon, dashboard hero, README art, and release screenshots.
- Settings migration from the single-channel 1.x configuration.

## 1.0.0 - 2026-11-15

- First public release.
- Native Windows setup window for Twitch username and Discord webhook.
- Live stream alerts with title, game, viewers, live duration, and preview image.
- Test webhook and last-stream example actions.
- Local settings stored per Windows user.
- Optional CLI and Task Scheduler support with once-per-stream deduplication.
- Custom app icon, version metadata, and Windows DPI-aware manifest.
