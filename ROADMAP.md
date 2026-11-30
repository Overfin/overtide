# Overtide Roadmap

This file separates implemented behavior from intended direction. It is not a promise of release dates. `CHANGELOG.md` has the release-by-release history; Stewarr's roadmap, which this file held until 2026-11, is in git history.

## The design

**The vision.** A library that keeps renewing itself, toward what the people of the server like. Overtide brings new titles in and takes weaker ones out, so the library drifts over time toward the operator's and people's preferences, and it keeps every disk under its threshold: a full disk would stop everything, so staying under it is Overtide's responsibility, and renewal happens within it.

**Foundations, kept from Stewarr.**
1. **Hardlinked bundles.** Overtide proves through the filesystem (device and inode) which files share the same data, so it knows exactly what a removal frees before it acts.
2. **What the torrent client knows**: when a torrent was added and last active, its seeding time, its ratio, whether its tracker is private. (Stewarr's Torrent Value, scored from a sampled history, is gone: once torrents stopped weighing on titles, it only ordered torrents that all go anyway.)
3. **Every action through the file's owner**: Radarr, Sonarr, the torrent client. Overtide deletes directly only what no service owns, checked again right before. One exception (user, 2026-11-29): qBittorrent can only remove a torrent with all its files or none, so when a removed torrent shares some files with another, Overtide removes it keeping its files, then deletes the files only that torrent used itself, automatic removal included, each checked just before (same device and inode, no service claiming it). Without it, the space a plan counts would never be freed.

**Roles.** Overfin values every title, in the libraries or not (tastes, viewing, requests, favourites, watchlist, ratings, new release, recently added, popularity, the operator's weights), and keeps requests and the limits on people. Overtide knows the storage, decides what to remove, and adds. **Overtide has no valuation of its own**: it keeps a copy of Overfin's scores, for its pages and its plans, read again when it plans.

**Removing.** The unit is a bundle: a title's files and every torrent sharing them, cross-seeds included. Torrents don't weigh on a title: a bundle is worth its title's Overfin score. Only real obligations hold a bundle back: what the operator kept (the `overtide-keep` tag on titles, the Kept list for torrents), a private tracker's seeding time (one setting, off by default), the minimum ratio. When a disk is over its threshold, torrents with no title behind them go first, the one inactive the longest first, then the lowest bundles, until it's back under. Overtide reads the scores of every title the libraries have (`/apps/v1/titles?inLibrary=true&fields=score`) and plans from that copy. Overfin out of reach: nothing is planned automatically.

**Adding** (redesigned 2026-11-28). Overtide decides when to add what, and watches what happens; Radarr and Sonarr do everything else (searching, grabbing, importing, upgrading, new episodes). A film goes to Radarr, a series to Sonarr whole, monitored, with their own search on add. At most 2 suggested series are in progress at once, so the library never fills with half series; a series that stops progressing for 7 days frees its place, kept if its first season is complete, else removed whole and not suggested again for 90 days. Wishes go first and aren't held by the day's limit or the series in progress. One page shows what's in progress, what's next and why it waits, and what's done. The earlier Adding (an importer of its own with Sonarr's import off, season-by-season pace, episode searches, upgrades, "Manage all", a webhook) took too much control of Radarr and Sonarr and left many series with a few episodes: it's gone. Adding was a separate app, Overswell, from 2026-10-30 until 2026-11.

**With Overfin** (user, 2026-10-25). Overfin gives its opinion, the least valuable titles in the libraries; Overtide decides what actually goes out, and when, from space and the rules above.
- **Removing:** when it needs space, Overtide removes from the titles Overfin values least (it reads every title's score, and skips what it can't remove).
- **The goal:** use the space up to each disk's target and keep titles rolling, so the library keeps evolving toward the people using it. A title's size never matters in choosing.
- **The target is soft:** adding goes first, and removal brings the disk back under its target. Only the critical threshold stops adding, until removal catches up.
- **Import lists are the operator's business** (user, 2026-11-06): Overtide never reads or changes them, and nothing of them goes to Overfin; what a list adds is taken like anything added by hand. What Radarr and Sonarr add from outside (by hand, by a list, by another app) is theirs: Overtide reads it at its next run and never searches it (no webhook since 2026-11-28). The removal form's optional import-list exclusion stays for operators who use lists, and so does `removal.auto_exclude_from_import_lists` (off by default; user, 2026-11-29): the same exclusion, for automatic removals, when the operator turns it on, so a list doesn't add back what was just removed.
- **Thresholds** (built 2026-10-25): each disk's target and critical are set in its settings on the Storage page; critical must be above the target.
- **Removing** (built 2026-10-25): files deleted through Radarr or Sonarr, the entry kept, always unmonitored (a series, its removed episodes), its tags left as they are. Overfin's scores are read again before every plan, opened by hand or made by automatic removal (and at startup).

**Safety.** Dry run first and by default ("would remove Y and Z, 12 GB"); then confirm (proposals approved by hand) and automatic.

**Look.** Overfin's control panel: the menu on the left, the same colours, cards, tables, forms and sliders, light and dark, no operator branding. The pages are a Svelte app on Overfin UI, the panels' shared kit.

**To try first, then adjust.** Not built: keeping disks a few points under their threshold (plans stop at the target). Automatic removal is available, as the third mode.

## Building it

1. ~~**Overtide's name in the code.**~~ Done (0.6.0).
2. ~~**Overfin as a service.**~~ Done (0.6.0): address and a key with Values, a connection test.
3. ~~**Built like Overfin.**~~ Done (0.6.0): module, pure-Go SQLite, distroless image, CI and releases, `deploy/`.
4. ~~**Overfin's look.**~~ Done (0.7.0): the menu on the left, Overfin's theme values, light and dark.
5. ~~**No valuation of its own.**~~ Done (0.7.0): the Jellyfin, Seerr, TMDB and IMDb adapters, their tasks and settings, the IMDb table and the Retention Value weights are gone. A title's value is Overfin's score, unchanged; what Overfin didn't score is protected, and without Overfin nothing is removed automatically. Overtide keeps a copy of Overfin's scores between reads (decided 2026-11-01): its pages show them, and asking only the least valuable titles couldn't fill those.
6. ~~**The removal planner.**~~ Done (0.7.0): lone torrents first, then titles by Overfin's score with their hardlinked torrents; no torrent care and no share per service; titles are kept by the `overtide-keep` tag, torrents by the Kept list; private torrents recognized, with an optional seeding time.
7. **Adding** (built; redesigned 2026-11-28, see the design above): Overfin (its wishes, then its suggestions) as the only source; added whole to Radarr and Sonarr with their own search; series a few at a time; watched, never managed; dry run says what would be added. To try, then adjust: the 2 series at once, the 7 days of no progress, and whether a series kept incomplete should rather go.
8. **Requests from Overfin** (built, as Overfin's wishlists, in turns Overfin decides): Overtide fetches them (its key's "Wishes to fetch"), adds them first, and tells Overfin what became of each.
9. **Leaving soon**, told to Overfin before a removal, so people get a last chance to watch.

## Later

- **Degrade, never fail closed.** Overtide must run with any *arr stack and any filesystem: no service, no direct filesystem access and no filesystem type is mandatory. A missing piece loses specific, documented abilities (hardlink bundles, unmanaged files, real disk usage, a torrent's link to its title), never the ones that don't depend on it. A root that can't be read is skipped, not the whole inventory (built); the rest is a standing rule.
- **Other services:** Lidarr, Readarr, Transmission, Deluge, rTorrent.
- **Per-tracker retention:** a hit-and-run window or ratio floor per tracker, on top of the global ratio floor and the Kept list. `Torrent.Tracker` is already known: this is policy on existing data.
- **Freed space checked:** after a removal, confirm the space predicted was actually freed, not only that the plan ran.
- **More filesystems:** reflinks and extents, ZFS, network filesystems, where they can be inspected reliably; elsewhere, fall back to reported sizes rather than fail.
- **A review list for confirm mode:** what confirm mode chose, approved or kept from one place, instead of finding it on the Plan page.
- **Probing services:** detect what an added service supports (API version, features), beyond the connection test.
