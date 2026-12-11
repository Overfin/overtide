# Overtide

Overtide is the library side of Overfin: it reads each title's value from
Overfin (its apps API, `/apps/v1/titles`), weighs it against what only it
knows (files, hardlinks, torrents, disk space), and decides what the server
keeps and removes. It also decides what to add: Overfin's wishes and
suggestions, handed to Radarr and Sonarr whole with their own search
(internal/adding), only while the disk has room (inventory.Room). Overtide
never searches, imports, upgrades or changes monitoring itself: Radarr and
Sonarr do. Adding was a separate app, Overswell, until 2026-11.
Built from Stewarr 0.5.0, archived since 2026-12-09. AGPL-3.0-only, public,
part of the Overfin project: it works the way Overfin's server does.

## Non-negotiable
- Never copy or port code from other projects. Build from the Radarr,
  Sonarr, qBittorrent and Overfin APIs and their official docs.
- Standard library first. Any new dependency needs a stated reason.
- This repo is public. Never commit details of the maintainer's own setup:
  domains, IPs, hostnames, usernames, emails, network layout or secrets. Use
  `example.org` and documentation IPs (192.0.2.0/24, 198.51.100.0/24) in
  examples.
- AI assistance is always disclosed: keep the README's "How it's made"
  section accurate, and end commits Claude contributed to with a
  `Co-Authored-By: Claude ...` trailer.
- Nobody reviews your code after you, so check your own work: a test that
  fails without your change, read what you touch and what calls it, and say
  plainly what you didn't check.
- Dry run stays the default: nothing is removed, or asked of Radarr and
  Sonarr, until the operator turns it off.

## Style
- Plain, idiomatic Go. Clear code over clever code.
- `gofmt`, `go vet ./...`, staticcheck and `go test -race ./...` must pass;
  CI (`.github/workflows/ci.yml`) runs them, govulncheck, and checks the
  committed panel (`internal/httpui/dist`) matches its sources.
- The pages are a Svelte app (`frontend/`) on Overfin UI, the panels'
  shared kit: its look and components, never restyled here. Lists with
  Edit/Delete, forms in a `FormModal`, confirmations with `ask`. The Go
  side answers JSON (`/api/…`, one routes_*.go per area) and pushes live
  revisions on `/ui/events`. After a change: `npm run check` and `npm run
  build` in `frontend/` (commit `internal/httpui/dist`), screenshots dark,
  light and on a phone.
- SQLite through `database/sql` and the pure-Go `modernc.org/sqlite`, as in
  Overfin: no cgo; the image is one static binary on distroless.
- Releases: a version tag (`v0.6.0`) publishes `ghcr.io/overfin/overtide`
  and a GitHub release (`.github/workflows/release.yml`); the version comes
  from the tag (`internal/product.Version`).

## Layout
- `cmd/overtide`: entry point
- `frontend/`: the panel (Svelte), built into `internal/httpui/dist`
- `internal/httpui`: the JSON API, sign-in, live updates, serving the built panel
- `internal/inventory`: what the services report, reconciled
- `internal/adding`: adding titles (Overfin's wishes and suggestions) to Radarr and Sonarr
- `internal/blocked`: the downloads Radarr and Sonarr blocked, settled; double episodes
- `internal/cleanup`: the removal planner (cleanup plans)
- `internal/removal`: a removal's files, checked on disk before it runs
- `internal/protection`: Retention Value (Overfin's scores, unchanged), and
  title and torrent protections
- `internal/services/*`: one client per service (Radarr, Sonarr,
  qBittorrent, Overfin…)
- `internal/torrentdriver`: the torrent client as Overtide uses it (qBittorrent's driver)
- `internal/videolength`: a video's length from its headers (Matroska, MP4)
- `internal/store`: SQLite
- `internal/tasks`: the scheduler (Scheduler-Spec.md)
- `deploy/`: Compose file for operators
