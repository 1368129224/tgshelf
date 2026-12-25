# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **Web management panel (`-web` / `-web-only`)** — a dependency-free panel (Go standard
  library only: `net/http` method+path routing, `html/template`, templates embedded in the
  binary) with two pages: a config editor that validates the form and writes values back
  into the TOML **in place** (comments, unknown keys and unchanged lines survive), and a
  browser for `download_path` (size, mtime, breadcrumbs, click-to-download with `Range`
  support, `SafeJoin` traversal guard). Optional HTTP basic auth via `-web-password`
  (env `TGSHELF_WEB_PASSWORD`), `-web-addr` (env `TGSHELF_WEB_ADDR`), `-web-user` and
  `-web-download` (env `TGSHELF_WEB_DOWNLOAD`) to browse a directory other than the one in
  the config. Default listen address is loopback (`127.0.0.1:8099`).
- **Inline media playback** — `/files/play` renders a `<video>`/`<audio>` element backed by
  `/files/raw` (inline disposition, exact MIME type, `Range` support for seeking); the file
  list only offers the player for containers a browser can usually decode.
- **File organising** — `/files/organize` renames a file to `x星-tag-名字` (configurable
  `[organize] template`, default `{{ .Stars }}星-{{ .Tag }}-{{ .Name }}`) and moves it into
  `[organize] path` (default `./organized`), with sanitised tag/title, collision-safe
  naming (`name (1).ext`), `SafeJoin` on the source and a copy+remove fallback across
  filesystems.
- **Single-page file workspace** — `/files` now lays out a file list, an inline player and
  the organise form side by side: clicking a file plays it in place and prefills the
  bottom-right form, so no page navigation is needed for watching or organising.
- **Workspace polish** — the file workspace gained instant search (file name / derived
  title / tag), a sort selector, a clickable 5-star rating that also works without
  JavaScript, a live preview of the organised file name, playback speed / loop / fullscreen
  controls, a draggable list width, a dark theme toggle, and keyboard shortcuts
  (`↑↓`/`jk`, `space`, `1-5`, `f`, `/`, `Ctrl+Enter`). Organising now advances to the next
  file automatically, and the player reports undecodable files with a download link.
- **Config page navigation** — a sticky section index, a sticky save bar and an unsaved
  changes indicator (with a leave-page guard) on `/config`.
- **Server-side ratings and "watched" state** — the panel now stores each file's star
  rating and whether it has been played in `panel_state.json` next to the config (atomic
  write, read-modify-write so two panels sharing a config directory do not clobber each
  other). New endpoints: `POST /files/rate`, `POST /files/watched`,
  `POST /files/organize-batch`, `POST /files/organize-watched` and
  `POST /files/organize-root`. Entries are dropped when a file is organised or deleted.
- **Multi-select and batch actions in the file list** — every row has a checkbox, the list
  header has "select all", and a batch bar offers *organise selected*, *mark watched* and
  *mark unwatched*. Each row also shows its saved rating and a 未看 / 已看 pair of tags;
  playing a file marks it watched automatically.
- **Phone client (`/m`)** — a minimal, installable page that only plays, rates and
  organises watched videos, plus a sheet to set the organise target path. A **已看**
  button next to *organise watched videos* marks the selected file watched by hand.
  Ships with `/manifest.webmanifest`, `/sw.js` and runtime-generated icons (served
  without basic auth so the browser can fetch them); the service worker caches only the
  shell assets.

### Fixed

- `tgshelf_config.toml` default template and `docs/configuration.md` now document
  `download.min_size`, `download.max_size` and `download.kinds`, which were missing since
  they were added to the loader.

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

[2.1.0]: https://github.com/1368129224/tgshelf/compare/v2.0.0...v2.1.0
[2.0.0]: https://github.com/1368129224/tgshelf/releases/tag/v2.0.0
