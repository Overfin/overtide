# Overtide

**The library side of [Overfin](https://github.com/Overfin/server): it brings in what your people want, makes room on your disks by removing what they want least, and keeps the library rolling.**

> This page describes the next release, 0.7.0, not out yet. The latest release is [0.6.0](https://github.com/overfin/overtide/releases/tag/v0.6.0), which `deploy/compose.yaml` installs.

Overfin knows your titles and your people: what they watch, ask for and like, and what's worth having that you don't have yet. Overtide knows what Overfin can't see: your disks, the files on them, the hardlinks between your library and your torrents, and what each torrent is doing. Together they keep a library that evolves toward the people using it:

- **Removing.** When a disk goes over its target, Overtide removes the titles Overfin values least, with every torrent that shares their files.
- **Adding.** Overtide asks Overfin what people wished for and what's worth adding, and decides when each title goes to Radarr or Sonarr, only while the disk has room. Radarr and Sonarr do the rest: searching, downloading, importing, upgrading.

Overfin decides; Overtide manages. Radarr, Sonarr and qBittorrent keep doing their jobs, and Overtide works through them, never behind their backs.

> **Status: early.** Overtide starts with adding off and removal in dry run: it plans and records what it would remove, and changes nothing. See [`ROADMAP.md`](ROADMAP.md) for what's next.

## Starting it

```sh
# config/ made by you, not by Docker (which would make it root's)
mkdir -p overtide/config && cd overtide
curl -fsSLO https://raw.githubusercontent.com/overfin/overtide/main/deploy/compose.yaml
curl -fsSL -o .env https://raw.githubusercontent.com/overfin/overtide/main/deploy/.env.example
# in .env, set MEDIA_DIR to your media and downloads, MEDIA_PATH to the path
# Radarr, Sonarr and your torrent client see them at, then:
docker compose up -d
```

Open the machine's address on port 8088 and create the admin account, with the setup code Overtide writes in its log at startup (`docker compose logs overtide | grep "Setup code"`). Then, under **Services**, add Radarr, Sonarr, qBittorrent, and Overfin: its control panel address, and a key made there under **Apps** with **Values** ticked (and, for adding, **What came and went**, **Wishes to fetch**, and **Categories and episode orders**). Adding is off until you switch it on in **Settings**: off (nothing added), dry run (reads only: the Adding page says what would be added), on. Radarr's and Sonarr's own importing (Sonarr's **Completed Download Handling**) must be on: Overtide doesn't import. [`deploy/README.md`](deploy/README.md) has the details.

Images are published for amd64 and arm64 at `ghcr.io/overfin/overtide`, with a signed attestation of how they were built.

## How it works with Overfin

| | Overfin | Overtide |
|---|---|---|
| Knows | titles, people's wishes and viewing | disks, files, hardlinks, torrents |
| Decides | each title's value, what to add first | when to add and make room, and how |
| Gives the other | each title's value | what's leaving soon |

Overfin values a title the same way whether it's on the server or not, and a title's size never counts: files and space are entirely Overtide's concern. A series is valued whole: each of its seasons has its series' value, and Overfin says which of them are worth more within it. Overfin never tells Overtide who watched or wanted what.

## Adding

Overtide decides **when to add what**, and watches what happens. Radarr and Sonarr do everything else: searching, grabbing, importing, upgrading, new episodes. Overtide never changes what's monitored, never searches on its own, never imports.

- **One source: Overfin.** What people wished for in Overfin comes first, in the turns Overfin gives (each account in turn, never who), read at every run; Overtide tells Overfin what became of each (looked for, downloading, not out yet, not found). Then what Overfin suggests adding, read every 30 minutes, in its order: the titles your libraries lack, the most valuable first. Overfin's key needs Values, What came and went, and Wishes to fetch.
- **Every 5 minutes**, a run reads Radarr's and Sonarr's titles and queues once, brings each title Overtide added up to date, and adds the next ones, at most 5 suggestions a run (wishes aren't counted).
- **Added whole, with their own search.** A film goes to Radarr, a series to Sonarr with every season (specials aside) and the seasons to come, monitored, tagged `overtide-added` (`overtide-requested` for a wish), at its destination (below), with Radarr's or Sonarr's own search on add. That's the last thing Overtide asks of it. An add Radarr or Sonarr answers with an error (too late, say) is looked for there: found with Overtide's tag, it's kept as added.
- **What's there is theirs.** A suggestion Radarr or Sonarr already has is skipped, whoever added it. A wish for a title they have without its files has it monitored and searched for (for a series, the seasons wished). A wish for a title Overtide already follows (a suggestion it added, a series done, other seasons of a series wished before) makes it a wish, told to Overfin, and has the wished seasons Sonarr doesn't follow yet monitored and searched for.
- **Series, a few at a time.** At most 2 suggested series are in progress at once, one added before it airs included: a new one starts only once one is complete (every aired episode has its file) or stopped progressing. Films don't wait for that.
- **A series that stops progressing.** No new episode for 7 days, or 21 with a download stuck in the queue: the series frees its place. It stays when its first season is complete, when someone wished for it, or when automatic removal isn't on ("confirm" or off); else, once Overfin no longer holds it for a last watch, it's removed whole through Sonarr, files included, and not suggested again for 90 days. Overtide never removes a series it didn't add. A wish that stopped (not found, kept as it is, or gone: deleted in Radarr or Sonarr, or its Radarr or Sonarr removed from the settings) is told to Overfin with a next try 30 days on, so it isn't handed back at once.
- **A film not found.** Nothing found for 7 days: the page says so, and Radarr keeps it monitored, to take it when a release appears. A title not out yet waits for its release without its clock running. A title deleted in Radarr or Sonarr, or whose Radarr or Sonarr is no longer in the settings, is gone, and frees its place.
- **Wishes prevail.** A wish goes whatever the day's limit, the series in progress or its folder's share; only a disk past its critical threshold holds it back. It counts toward the day, so suggestions get only what wishes leave.
- **Titles a day.** At most so many titles are added in 24 hours, in each Radarr or Sonarr root folder given its own number (in its disk's settings on the Storage page), and in all the others together (10 by default; a series counts once).
- **Cooldown.** A title that left the libraries in the last 6 months isn't suggested again, whoever removed it: Overfin keeps that history (`/apps/v1/history`).
- **Skip.** Any title in the Adding page's Next list can be skipped: it isn't added, wish or suggestion, until you undo the skip (the Skipped list). Overfin isn't told.
- **Room.** Nothing is added to a root folder past its disk's critical threshold, nor a suggestion to one over its share of the disk (below).

Overtide before this version did much more (its own importer, season-by-season pace, episode searches, upgrades, "Manage all", a webhook in Radarr and Sonarr). At its first run, this one takes away the webhook it made, named "Overtide", and forgets that state. Titles it handled stay in Radarr and Sonarr as they are. Turn Sonarr's **Completed Download Handling** back on (Settings, Download Clients) if you had turned it off for Overtide's importer.

## Blocked imports

Radarr's and Sonarr's own import stays on. What they blocked in their queues (a pack in another episode order, files of two segments, a release matched by ID, a film among several files), Overtide can settle, with its own switch in **Settings** (off, dry run, on), every 5 minutes:

- **Series.** The download's own files, as the torrent client lists them (never another download's in a folder of the same name), are told apart by their titles, their numbers when nothing else can be meant by them, an anime's absolute numbers, their lengths against the episodes' (a file of two 11-minute segments), and TMDB's other orders, through Overfin. A file is imported through Sonarr's manual import only when one answer fits, and only to episodes without their file. A file whose number and length say different episodes waits for your choice.
- **Films.** The download's one video file goes to the film Radarr grabbed it for, if the film has none.
- **Double episodes.** Once an hour, an aired episode without a file whose previous episode's file holds both ("S04E01 & 2", "S01E01-02", "S01E01E02", by its name in the torrent it came from) has that torrent's file imported again with all its episodes: Sonarr replaces the old file and names the new one for both, as Overfin reads them.
- **What's left waits** on the Adding page, each file with why: Choose episodes (or the film), or Ignore. A download with nothing left to import leaves the queue; its files stay in the torrent client, seeding.

Connect Overfin for TMDB's side of this: Overtide has no TMDB token of its own. Without it, only titles in the files' names settle them.

## Where titles go

In Settings, **Where titles go** lists the destinations: a Radarr (films) or a Sonarr (series), a root folder and a quality profile, either for one of Overfin's categories or for every title of that kind. A title goes to the first destination of a category it fits (Overfin says which, by what TMDB knows of it: kind, genres, original language, age), else to its kind's "every title". Say, Anime to its own Sonarr and folder, everything else to the usual ones. With no destination for its kind, a title goes to the first Radarr or Sonarr, when that one has a single root folder and quality profile.

## Removing

- **Values come from Overfin, unchanged, before every plan.** Overtide reads every title's score from Overfin at startup and before each cleanup plan, opened by hand or made by automatic removal (it takes seconds). A film's value is Overfin's score for it, a season's is its own, a series' is its best season's. A title Overfin hasn't scored is never removed automatically. Without Overfin, cleanup plans propose nothing and automatic removal removes nothing, not even torrents that back nothing in the library; removing one title or torrent by hand still works.
- **Removed, not forgotten.** Removing a title deletes its files through Radarr or Sonarr; the title stays there, unmonitored (a series, its removed episodes), so it isn't downloaded again on its own.
- **It knows what a removal really frees.** Overtide reads your file system and proves which files are hardlinks of which: a title in your library, the torrent it came from, its cross-seeds. Removing a title alone, while a torrent still holds the same file, frees nothing, so Overtide never proposes it that way.
- **Bundles, removed together.** A title goes with every torrent that shares its files, cross-seeds included. A torrent backing several titles or seasons (a pack) ties them: they go together, at the turn of the most valued of them, or not at all, and never while one of them is kept or held back; the pack's own files count once. Torrents that back nothing in the library (superseded, orphaned, unassociated) go first, the one inactive the longest first; cross-seeds of one another are removed together, since each alone frees nothing, and only once every one of them has met its seeding time and ratio. Removing a torrent by hand lists the torrents using the same files: a file goes only when all of them go, so removing one alone never deletes what another seeds. A torrent added less than seven days ago is never removed on its own.
- **Copies instead of hardlinks.** A torrent whose files the library holds as copies, not hardlinks, isn't planned while its title is there. Once its title is removed, it backs nothing in the library and goes first, as any lone torrent.
- **You keep what you want.** **Keep** on a title's page or in the cleanup plan tags it `overtide-keep` in Radarr or Sonarr (you can set the tag there yourself too); a torrent goes on the Kept list. The **Kept** page lists both; nothing kept is ever planned for removal until you take it off.
- **A last watch.** Before a plan removes a title, Overtide asks Overfin whether someone keeps it for later or is partway through it (its key's "What came and went"): a film by its TMDB ID, a series or a season by its TVDB ID and Sonarr's season number, which Overfin matches to the seasons its files are in. Such a title is held a week: those people see when it leaves, and the plan takes the next title instead. On its date, it goes if it's still among the least valued. Removing a title by hand doesn't wait, and dry run asks nothing.
- **Just added.** No title is removed for 30 days after its files came, whoever brought it in (adding, an import list, you by hand): a film whole, a series season by season, so people have time to watch it.
- **Private trackers.** An optional setting keeps private torrents, and the titles they share files with, until they've seeded a number of days. Off by default. It needs qBittorrent 5, the first to say which torrents are private: with an older one, none counts as private.
- **Every removal is a plan first.** It shows exactly what would happen and how much it frees, and it's checked again just before running. Library files are removed through Radarr or Sonarr, torrents through qBittorrent. Overtide deletes a file itself only when no service claims it.
- **It frees what it planned, or it stops.** Just before a removal from a cleanup plan runs, what it frees is counted again: a file hardlinked elsewhere since (a cross-seed tool's) or used by another torrent makes it free less, and it's refused when it frees under 90% of the plan. A library file a torrent not being removed uses at the same path stays, by hand too. Titles or seasons one pack backs are removed in turn, the one with the pack first, and the others are skipped when it doesn't go. After each removal, Overtide reads the disk's free space again: when it didn't gain half of what was planned (a ZFS or btrfs snapshot, a recycle bin, a file held open), automatic removal pauses on that disk for 24 hours, the Storage page saying so; saving the disk's settings resumes it. Removals under 1 GiB aren't measured, and a disk being written to meanwhile (downloads) can pause it too.
- **Three modes for automatic removal:** off, confirm (it picks, you approve) and automatic. And dry run, on by default, over every removal, by hand or automatic.

## Disks

Overtide finds your disks from the folders your services report, and gives each two thresholds:

- **Target** (90% by default): the usage Overtide steers toward. It isn't a wall: adding goes first, and removal brings the disk back under its target. So your space stays used, and titles keep rolling.
- **Critical** (95% by default): the one hard stop. Past it, Overtide adds nothing more there until removal catches up. A disk Overtide can't read or doesn't know stops adding too, except in dry run; so does every disk while the last file reconciliation couldn't read some folders whole, as what it missed would be missing from the usage. What Radarr and Sonarr grab on their own (new episodes of the series they follow, upgrades) is theirs.

Space used by things outside Overtide's view is set aside, not counted against it.

## The pages

- **Renewal**: **Adding** (what Overtide added and how each title is doing, what comes next and what holds it back, what's done), **Removal plan** (what would be removed to bring each disk back to its target) and **Kept**.
- **Home**: each disk's state, the library and torrent totals, services' health, what cleanup has done so far.
- **Library**: your films and series, searchable, with Overfin's value.
- **Torrents**: every torrent, what it backs, what removing it would free, its cross-seeds; and those qBittorrent still lists after their files left the disk, which take no space and can be removed from qBittorrent in one go.
- **Unmanaged files**: files on disk no service claims, removed by hand only.
- **Storage**: each disk, its free space, and its settings (target, critical, root folders).
- **Statistics**: what came and went over time, each disk's use, and Overfin's measures of how the library is used (what arrived and got watched, what left and was missed).
- **Services**, **Tasks** (the background work, with **Run now**), **History** (every removal, simulated or real), **Settings**.

## Concepts

### Torrent states

Every torrent Overtide knows is in one of four states:

- **Current**: it backs a title in the library right now, proven by Radarr's or Sonarr's import history or by the files themselves. A cross-seed of a current torrent is current too.
- **Superseded**: it backed a release since replaced by a newer import of the same title.
- **Orphaned**: it was imported for a title Radarr or Sonarr no longer has.
- **Unassociated**: nothing links it to the library. That isn't proof it's safe to remove; Overtide just has no basis to tie it to anything.

### Torrents and titles

A torrent has no value of its own: it never adds to a title's value or takes from it. A torrent goes with the title whose files it shares, and holds that title back only when something requires its files to stay: you kept it, its private tracker's seeding time isn't reached yet, or its ratio is under the minimum set in `config.json` (`protection.min_torrent_ratio`). Everything about a torrent comes from what qBittorrent reports: when it was added and last active, its seeding time, its ratio, whether its tracker is private.

## Paths

Overtide finds files where Radarr, Sonarr and qBittorrent say they are, so **every container that touches your media must mount it at the same path**. For example, all of them mount `/mnt/media` (on the host) at `/data` (inside). If your downloads live apart from your library, add the second folder in `compose.yaml` the same way. When a path a service reports can't be seen, the **Storage** page says so.

## Development

Plain Go, standard library first, like Overfin. SQLite through `database/sql` with a pure-Go driver, so the build needs no C compiler.

```bash
go test -race ./...
go run ./cmd/overtide -config ./config.json
```

The database and the daily logs always go under `/config` (`/config/state`, `/config/log`), so that folder must exist and be writable, even when the config file is elsewhere.

The panel is a [Svelte](https://svelte.dev) app in `frontend/`, on [Overfin UI](https://github.com/overfin/ui), the look and components every Overfin panel shares. It's built into `internal/httpui/dist`, which is committed, so building Overtide needs no Node. After changing `frontend/`:

```bash
cd frontend
npm ci
npm run check
npm run build   # into internal/httpui/dist; commit it
```

CI runs formatting, vet, staticcheck, govulncheck, the tests with the race detector, and checks the committed panel matches its sources. Pushing a version tag (`v0.7.0`) publishes the image and a GitHub release. [`config.example.json`](config.example.json) shows the settings file's shape, for debugging or scripted setups.

## Further reading

- [`SECURITY.md`](SECURITY.md): what Overtide protects, and how, as the code stands.
- [`ROADMAP.md`](ROADMAP.md): Overtide's design and what's next.
- [`ARCHITECTURE.md`](ARCHITECTURE.md): the model and the technical architecture.
- [`Scheduler-Spec.md`](Scheduler-Spec.md): the background task scheduler.
- [`CHANGELOG.md`](CHANGELOG.md): what changed, release by release.

## Origins

Overtide is built from [Stewarr](https://github.com/C0PT3R/stewarr) 0.5.0, with its full history. Its adding was split out into Overswell on 2026-10-30 and merged back in 2026-11. Stewarr began as a storage-pressure cleanup experiment called **Spartarr** (first proposed as the regrettable **Shovitupyoarr**), then became **Togetharr**, **Connarr** and **Stewarr**. Stewarr was a standalone tool for any *arr stack; it is archived since 2026-12-09, and Overtide, the one made to work with Overfin, carries on.

## How it's made

Overtide's maintainer defines its product vision, architecture, security model and engineering rules, and retains authority over design decisions. Claude (Anthropic's AI) writes most of the code within those rules. Claude's commits carry a `Co-Authored-By: Claude` trailer. The code is checked by automated tests, linters, the dry run (on by default) and the rules in [SECURITY.md](SECURITY.md). It hasn't had an independent security review yet.

## License

Copyright © 2026 C0PT3R. Licensed under the [GNU Affero General Public License, version 3](LICENSE) only (AGPL-3.0-only).
