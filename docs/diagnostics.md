# Delivery history and diagnostics

## History

The dashboard's **History** view records delivery outcomes locally:

- live posts, live-message edits, and stream-end cleanup,
- filtered or rate-limited skips,
- going-live-soon reminders, viewer milestone messages, missed-stream catch-up
  notes/posts, and ops-alert deliveries,
- Discord and Twitch delivery errors,
- test/sample posts.

Each record includes the streamer, destination label, stream ID, title, game,
message ID, a Discord message link when available, and a reason. History is
stored in `delivery-history.json` next to `config.json`, is capped at 1,000
entries, and is written with `0600` permissions.

History never stores webhook URLs, webhook tokens, secret-store IDs, or the
dashboard token. **Clear history** removes the records without touching
streamers, destinations, templates, or settings. **Export CSV** downloads the
currently filtered records.

## Diagnostics

Use **Settings → Diagnostics → Copy diagnostics** or **Download diagnostics** to
produce a redacted support bundle. The same JSON is available from:

- `GET /api/diagnostics`
- `TwitchLiveNotifier --doctor`

The bundle contains:

- app/version, Go version, platform, data/config paths, uptime, last check,
- streamer counts (total/enabled/live/errors),
- destination labels and health (enabled, invalid, last error),
- recent errors and recent delivery history,
- update status and install-job state.

It never contains webhook URLs, tokens, secret IDs, or raw config secrets.
Strings are redacted before output, and the update status is round-tripped
through the redactor so future nested fields are covered too.

## Health, metrics, and ops alerts

- `/healthz` keeps reporting liveness, last-check age, uptime, pause state, and
  counts, and also exposes `last_wake_at`, `consecutive_check_failures`, and
  `ops_alert_active` when set. A paused monitor is healthy.
- `GET /api/metrics` serves Prometheus text exposition (`version=0.0.4`) with
  bounded series such as `tld_up`, `tld_version_info`, channel/destination
  counts, live streams, last check time, check summaries, delivery totals by
  kind/level, backup snapshot count, and undo availability. It never includes
  URLs, stream titles, logins, or tokens.
- Optional `ops_alerts` posts watchdog messages to a Discord webhook for stale
  checks (older than 3× the active poll interval), consecutive check failures
  (default threshold 3), and invalid destinations when enabled. Alerts repeat at
  most once per cooldown (default 30 minutes), post a recovery message when the
  condition clears, and optionally call `heartbeat_url` with a GET after clean
  checks. The ops webhook URL is stored as a secret like other destinations.

## Snapshots, backups, and undo

- Automatic encrypted snapshots live in `config-backups/` next to
  `config.json`, capped at 10, and use a local `backup.key` (0600). List,
  restore, or delete them with `GET /api/backups`,
  `POST /api/backups/{name}/restore`, and `DELETE /api/backups/{name}`.
- `POST /api/backup/export` returns a passphrase-encrypted `.tldbackup` file
  (AES-256-GCM with PBKDF2-HMAC-SHA256, 600,000 iterations); the passphrase must
  be at least 8 characters. `POST /api/backup/import` restores one.
- Snapshots and passphrase backups include webhook URLs and secrets. Treat them
  like passwords; they are never part of diagnostics or history.
- Destructive changes increment the config `revision` and push an undo entry.
  `GET /api/state` exposes `revision`, `undo_available`, and `undo_label`;
  `POST /api/undo` restores the previous config and rejects a stale revision (or
  nothing to undo) with `409`. The undo stack keeps 20 changes in memory only.
- `GET /api/events` is the dashboard SSE stream: a `hello` event with the
  current revision, revision change events with a reason, and a 20-second
  heartbeat.

## HTTPS, proxies, and background service

- `--tls-cert` and `--tls-key` enable HTTPS together; `--tls-self-signed`
  generates or reuses a local ECDSA P-256 certificate under
  `<settings folder>/tls/` (0600) and cannot be combined with the cert/key
  flags. With TLS enabled and no explicit URL, `--healthcheck` probes `https://`
  and accepts the self-signed certificate only in self-signed mode.
- `--trusted-proxies` (comma-separated IPs/CIDRs) merges with
  `trusted_proxies` in settings. `X-Forwarded-For` is consulted only when the
  direct peer is trusted, walking right-to-left; the resolved client IP is used
  for dashboard API auth throttling. It never bypasses authentication.
- `--install-service`, `--uninstall-service`, and `--service-status` manage a
  native background service: hardened systemd user unit
  `twitch-live-notifier.service` on Linux, LaunchAgent `com.twitchlivenotifier`
  on macOS (logs under `<settings folder>/logs/`), or logon scheduled task
  "Twitch Live to Discord" on Windows. Only one action or mode may be chosen at
  a time.

## Support workflow

1. Reproduce the problem and note the streamer, destination label, and time.
2. Open **History** and filter by that streamer or action.
3. If the post never appeared, check the record's reason and the destination
   health on the Destinations page.
4. For outage-style problems, check `/healthz`, `--service-status`, and the
   configured ops alerts or metrics before restarting.
5. If you need to share details, use **Copy diagnostics** rather than a
   screenshot of the destination editor.
6. Never post a with-secrets backup, a `.tldbackup`, `config-backups/`,
   `backup.key`, `secrets.json`, or `secret.key` publicly.

## Why a stream was skipped

Common reasons include:

- a game/title include or exclude rule,
- a per-route filter rejected that route while another route posted,
- minimum viewers,
- alert delay or cooldown,
- quiet hours or an allowed-day rule,
- the destination is paused, invalid, or rate-limited,
- the stream was already posted to that destination,
- the stream started while the app was offline and catch-up is off or outside
  its 12-hour window,
- the Twitch check failed.

Filtered streams still update live status and do not consume dedupe. A failed
Discord post does not record the stream ID, so the next check retries it.
Catch-up posts, going-live-soon reminders, viewer milestones, and ended-message
cleanup never ping.
