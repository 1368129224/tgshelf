# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.2.1] — 2026-12-30

### Fixed

- **Bot startup resilience & shutdown deadlock fix** — fixed a `defer` ordering deadlock where an unexpected bot exit (such as a transient `getMe` / proxy timeout) left `run()` blocked waiting on the web dashboard instead of shutting down cleanly; added exponential-backoff auto-retry (2s–30s) in `runBotSupervisor` when `-web` is enabled so temporary proxy or network hiccups recover automatically (or immediately via config hot-reload) without silently leaving the bot offline.

### Improved

- **Mobile dashboard UX** — added a fixed 5-tab bottom navigation bar (`<= 820px`) with active task badge and safe-area inset support, responsive card layouts for download tasks and files (`<= 760px`) eliminating horizontal scroll, 2-column compact KPI grid, `16px` mobile form inputs preventing iOS Safari auto-zoom, scrollable filter pills, `playsinline` video preview, stacked mobile log lines, and bottom-nav-aware save bar and toast positioning.

## [2.2.0] — 2026-12-29

### Added

- **Built-in Admin Dashboard (`-web` / `-web-only`)** — dependency-free web console built on the Go standard library (`net/http`, `embed`, `crypto/pbkdf2`, `crypto/hmac`) with dark/light themes, auto-refresh, and mobile responsive sidebar:
  - **Overview & statistics** — runtime status, active/historical task counters, real-time disk usage (`statfs`), per-tag directory storage breakdown (click to jump), media kind distribution, and separate `.parts` staging tracking.
  - **Download task monitor** — live byte/item progress bars, smoothed transfer speed, current filename, persisted failure reasons, status & keyword filtering, one-click task cancellation, and terminal task history purge.
  - **Download file browser** — `SafeJoin`-guarded directory navigation with breadcrumbs, sorting/filtering, inline modal media preview (video/audio/image with HTTP `Range` seeking), attachment download, and confirmed regular-file deletion.
  - **Comment-preserving config editor** — full-form editing for all TOML sections (`bot_token`/`api_hash` masked and preserved when omitted), `Config.Validate()` enforcement before writing, and atomic in-place TOML updates (`SaveKeepingComments`) that keep comments, formatting, and unknown sections intact.
  - **Session login & admin password management** — dedicated login screen with signed `HttpOnly` session cookies (compatible with HTTP Basic Auth and reverse proxies), logout button, PBKDF2-HMAC-SHA256 salted credential storage (`web_auth.json`, `0600`), and forced global session invalidation requiring re-login after changing username or password.
  - **Hot-reload & service restart** — in-process bot supervisor hot-reloading (`POST /api/system/reload` and **Save & Hot-Reload**) that applies updated config, MTProto/proxy settings, download paths, and dynamic log level without dropping the web console, plus a graceful **Restart Service** action (`POST /api/system/restart`) with active-task safety guard.
  - **System info & log viewer** — redacted runtime/config summary and tailing log viewer (`data/tgshelf.log`) with level and keyword filtering.

## [2.1.0] — 2026-11-24

### Added

- **Channel keyword search (`/search`)** — server-side photo/video search (`messages.search`) with hit preview, total size summary, tag-based batch download, and per-item `FILE_REFERENCE` refresh for long-running batches.
- **Collision-safe custom filenames** — existing files with the same name and a different size are never overwritten (`name (1).ext` automatic deduplication with full resume and `skip_same` support); untitled audio tracks fall back to `Performer - Title.<ext>`.
- **CI/CD pipelines** — automated `CI` gate protecting `main`, rolling `dev` pre-release builds, and tag-driven multi-arch GHCR & release builds.

### Fixed & Improved

- Enforced admin-only access on `/show_config` (`/config`), per-chat task ownership on cancel/retry, and added the `/cancel_all` command alias.
- Preserved leading/trailing spaces in 2FA passwords, prevented stale login wizard state resurrection, surfaced `FLOOD_WAIT` immediately during login, and acquired the session lock before rotating old sessions in `-login`.
- Fixed takeout `FileMaxSize` MiB-to-bytes conversion and `invokeWithTakeout` wrapping on `finishTakeoutSession`; closed `dcpool` on each reconnect; added TLS handshakes for `https://` proxies.
- Enforced `FILE_REFERENCE` refresh cooldowns, `fsync`ed `.part` files before persisting `.state` bitmaps, rejected escaping/dangling symlinks in `SafeJoin`, and fixed `-config` > `TGSHELF_CONFIG` CLI precedence.

## [2.0.0] — 2026-11-10

First stable release: one static Go binary that talks MTProto directly and files
Telegram media into per-tag folders.

### Added

- **Download kernel** — native MTProto downloads over shared upstream protocol
  middlewares: multi-chunk concurrency, per-file thread count and cross-file
  concurrency limits, dynamic chunk scheduling, and checksum verification.
- **Resumable downloads** — bitmap-based progress that survives restarts, a
  `.parts` temp directory per tag, and atomic final rename so a half-written file
  never appears under its final name.
- **Connection pool** — one connection per data centre plus several TCP
  connections inside a single DC, which lifts throughput well past the
  single-connection server-side cap (see [docs/performance.md](docs/performance.md)).
- **Reference refresh** — expired file references (`FILE_REFERENCE_EXPIRED`) are
  re-resolved in place, so long downloads continue instead of failing.
- **Single-instance guard** — an OS file lock (`flock`) prevents two processes
  from sharing one Telegram session directory.
- **Persistent state** — tasks, the download queue and resolved entities are kept
  on disk; unfinished work is picked up again after a restart and stale tasks are
  closed on startup.
- **Bot UI** — link resolution for single messages and albums, tag keyboards
  using short callback IDs (well inside the 64-byte limit), throttled progress
  cards with smoothed speed and a persistent cancel button, and a final summary
  with elapsed time, succeeded/total count and average speed.
- **Task manager** — `PENDING`/`RUNNING` queue with real cancellation of queued
  items, a `max_concurrency` gate, and per-link progress routing.
- **Commands** — `/start`, `/help`, `/status`, `/cancel [id|all]`,
  `/show_config` (secrets masked), `/sync`, `/login`, `/logout`.
- **Login wizard** — in-chat phone number, login code and 2FA password entry,
  plus an equivalent `-login` CLI flow.
- **Download filters** — extension allow/block lists, size bounds, media kinds,
  `skip_same`, extension rewriting from file headers, optional description files,
  takeout sessions and configurable filename templates.
- **Safe naming** — per-tag folders with sanitised, length-limited names and path
  traversal protection.
- **Observability** — structured logs with `task_id`/`link`/`tag`, size-based
  rotation, sensitive-value redaction at the zap core level, and panic recovery
  around both task goroutines and handlers.
- **Configuration** — TOML with validation and defaults, `TGSHELF_CONFIG` and
  `TGSHELF_BOT_TOKEN` overrides, and a generated config template on first run.
- **Deployment** — multi-stage distroless image running as `nonroot` with a
  built-in `-health` probe, amd64/arm64 builds, a Compose example, and a
  zero-dependency static binary for non-Docker use.
- **Docs** — [architecture](docs/architecture.md), [configuration](docs/configuration.md),
  [login](docs/login.md), [performance](docs/performance.md) and [FAQ](docs/faq.md).

### Security

- Bot token, API hash, proxy credentials, phone numbers, login codes and 2FA
  passwords never reach the logs; `/show_config` shows masked values only.
- Optional allowlist (`allowed_user_ids`) and a separate admin list
  (`admin_user_ids`) for account-level management commands.

[2.2.1]: https://github.com/1368129224/tgshelf/compare/v2.2.0...v2.2.1
[2.2.0]: https://github.com/1368129224/tgshelf/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/1368129224/tgshelf/compare/v2.0.0...v2.1.0
[2.0.0]: https://github.com/1368129224/tgshelf/releases/tag/v2.0.0
