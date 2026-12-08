# Security

This file describes what Overtide does today, as the code stands, not what
it plans to do. A change that makes one of these statements untrue updates
this file in the same commit. Each rule is one promise that can be checked
against the code; what the code does beyond it, on purpose, is listed under
it as an exception.

Overtide has one admin account and works for one operator. It holds keys to
Radarr, Sonarr, Prowlarr, qBittorrent and Overfin, and it can delete files
through them: the rules below are about who can make it do that, and what it
deletes on its own.

Words used below:
- **removal** is what deletes titles and torrents to free disk space: by
  hand from the Plan page, or by automatic removal;
- **a plan** is what removal proposes before deleting anything;
- **adding** is what decides which titles go to Radarr and Sonarr (wishes,
  suggestions); they fetch them.

## Rules

### Who can reach what

1. Overtide listens on plain HTTP (`server.listen`, `:8088` by default). For
   HTTPS, put a reverse proxy in front of it.
2. Open to anyone who reaches the port:
   - the panel's own files (they hold no data, and show the sign-in page);
   - `/healthz` (it answers `ok`);
   - `/api/session`, `/api/setup` and `/api/login`, what signing in needs.

   Every other `/api/` and `/ui/` route needs a valid session. Without a
   database, none of them answers.
3. Until the admin account exists, setup creates it with a one-time code
   that Overtide writes in its log at startup; its wrong tries are limited
   like passwords (rule 6). Whoever reaches Overtide without reading the
   log can't make the account.
   - Exception: no code is asked when the connection itself comes from
     loopback (its own address, never a header) and the panel is opened by
     an IP address or `localhost`. Opened by a name, a hostile page could
     point a name of its own at Overtide (DNS rebinding), so the code is
     asked; through a reverse proxy (one in `server.trusted_proxies`, or
     sending `X-Forwarded-For`, `Forwarded` or `X-Real-IP`), it's asked
     too. A proxy on the same machine that sends none of these and rewrites
     `Host` to an address looks like a local browser.
   Once it exists, setup is refused: there is no second account and no
   reset from the web. Erasing `auth` from `config.json` and restarting puts
   Overtide back in first-run setup, and ends every session of the former
   account.

### Signing in and sessions

4. The password is kept as a bcrypt hash (Go's default cost) in
   `config.json`, at least 8 bytes. A login always runs the bcrypt check,
   even when the username is wrong, and answers the same message either way.
5. At most two password checks run at once: signing in, and changing the
   password.
6. Failed logins are limited per address, in memory: four tries free, then
   each try locks that address out for 15 seconds more per try past four,
   up to 5 minutes. A try is counted before its password is checked, so
   tries sent all at once get no more than tries sent one after the other.
   A correct login clears the address's count. The limiter holds at most
   1,000 addresses. Each IPv6 address counts on its own.
7. The address counted is the connection's. Behind a reverse proxy, list it
   in `server.trusted_proxies` (addresses or CIDR ranges, empty by
   default). From a listed proxy, the address counted is the rightmost
   `X-Forwarded-For` entry that isn't a listed proxy; from anyone else, the
   header is ignored. Without the setting, everyone behind a proxy shares
   one count.
   - Exception: a client inside a listed range can name any address. List
     only your proxies.
8. A session is a random 32-byte token in the `overtide_session` cookie:
   `HttpOnly`, `SameSite=Strict`, `Path=/`, for 30 days. The database keeps
   only the token's SHA-256. Every request looks the session up; signing out
   deletes it, and changing the password deletes every session but the new
   one of the browser that changed it.
9. The cookie is `Secure` when the request came over HTTPS: Overtide's own
   connection, or `X-Forwarded-Proto: https`, believed from anyone (it can
   only make that client's own cookie stricter).

### Requests from the browser

10. A write (anything but GET, HEAD and OPTIONS) whose `Origin` names
    another host than the request's is refused. A POST, PUT or PATCH must be
    `application/json`, which another site's page can't send without the
    browser asking first.
11. The panel's JSON bodies are read up to 1 MB, and unknown fields are
    refused.
12. Every answer carries a Content-Security-Policy allowing only
    Overtide's own files (no inline script, no frames around it),
    `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff` and
    `Referrer-Policy: no-referrer`.
13. Saved API keys and passwords never go back to the browser: the Services
    page shows only whether a service has one. When a service's address
    changes to another server, its saved key or password is dropped and
    must be given again, so it's never sent to the new address.

### Calls to other services

14. Overtide calls only the addresses set under Services.
15. It follows a redirect only to the same host and port (or from http to
    https on their usual ports), never from https to http, and only with
    the same method. Every call has a timeout: 20 seconds for Radarr and
    Sonarr, 30 for Prowlarr, qBittorrent and Overfin. Answers are read up to
    512 MB, error bodies up to 64 KB. A failed call says where it was sent.

### Overfin

16. Overtide reads Overfin with a key made in Overfin's control panel
    (Apps), sent as a bearer token and kept in `config.json`. With it,
    Overtide reads Overfin's scores, what Overfin suggests adding, what left
    the libraries, categories, wishes, the server's name, its measures of
    how the library is used and episodes' lengths. It writes two things:
    what became of each wish, and the titles it plans to remove
    (departures), which Overfin may hold for a last watch. Overfin decides
    what the key may read and write.

### Radarr's and Sonarr's events

17. Overtide makes no webhook in Radarr or Sonarr and takes no event from
    them: adding reads their titles and queues every 5 minutes.
18. At its first run, Overtide deletes the Connect entry an older Overtide
    made in each Radarr and Sonarr (named "Overtide", sending to
    `/events/arr`), and no other.

### What removal deletes, and what holds it back

19. Removal is in dry run by default (a `config.json` without the setting
    too): plans are made and recorded in History, and nothing is deleted.
    Dry run is read when a removal is admitted and again when it runs;
    either one in dry run keeps it dry. Removal's dry run covers removal
    only; adding has its own switch (rule 27).
20. Library files are deleted through Radarr or Sonarr; complete torrents
    through qBittorrent (with their data, or without it when another
    torrent uses the same files); incomplete torrents of a title through
    Radarr's or Sonarr's queue. Overtide deletes a file itself only when
    it's an unmanaged file (no service claims it; by hand only) or a file of
    a removed torrent that no other torrent uses. Just before, it checks
    the path is still the regular file the plan showed (same device and
    inode) and that no service claims it now.
21. Automatic removal has three modes: off (the default), confirm (it
    plans, a human removes) and automatic. It runs only while a disk is over
    its target, only on the disks and services its settings allow,
    and only with Overfin set: before each plan it reads Overfin's scores
    again, and makes no plan when that fails. Without Overfin, plans propose
    nothing. A plan proposes nothing either while the last file
    reconciliation couldn't read some folders whole (a permission or I/O
    error; a file that vanished during the walk doesn't count), until one
    reads them all. A removal queued by automatic mode doesn't run if the
    mode was turned off since.
    - After each removal, Overtide reads the disk's free space again, and
      keeps reading it for up to 3 minutes (a filesystem like ZFS frees
      space a while after a delete). When it didn't grow by half of what
      the removal planned (a snapshot, a recycle bin or a file held open
      keeps the space), automatic removal pauses on that disk for 24
      hours, or until the operator saves the disk's settings; the Storage
      page says so, and removals it queued there don't run meanwhile.
      Removals freeing less than 1 GiB on a disk aren't measured.
22. A plan never includes:
    - a title Overfin hasn't scored;
    - a kept title (the Kept list, or the `overtide-keep` tag, asked of
      Radarr or Sonarr again just before; an app that can't answer keeps
      its title);
    - any title, for 30 days after its files came, whoever brought it in
      (adding, an import list, the operator by hand; a series season by
      season);
    - on its own, a torrent added less than 7 days ago, or with no known
      date;
    - a torrent under the minimum ratio or, when set, a private tracker's
      seeding days, nor the title it shares files with.
23. Automatic removal also leaves out unassociated and incomplete torrents,
    unless their settings allow them.
    - Exception: a torrent that shares its files with one Overtide knows
      counts as known.
24. In a plan, torrents sharing files (cross-seeds, or several torrents on
    the same path, in one qBittorrent client or several) go together or
    not at all, and a file goes only when every torrent using it goes.
    Before deleting, Overtide asks every qBittorrent client again which
    torrents use the files; one that joined since, in any client, holds
    the group back, and when a client can't say, the torrent and its files
    stay. A torrent whose files all stay anyway (another torrent uses
    them) goes without them, nobody asked.
    A library file goes the same way: when a torrent not being removed
    uses it at its very path (as the plan knows, or as any qBittorrent
    client says just before), it stays and its removal is refused, by hand
    too.
    Automatic removal takes such a group only when every torrent in it met
    its seeding time and ratio.
    - Exception: by hand, one torrent of a group can be removed alone; its
      shared files stay.
25. Every removal is rebuilt and checked again just before it runs, and
    recorded in History before anything is deleted. It names each torrent
    by its client and hash: the same hash in another qBittorrent client is
    another torrent, and its files are kept with it: it doesn't back a
    title, nor go with one, by the other client's files. A removal queued
    before torrents had their client in it names a bare hash; it runs only
    when a single client has that hash, and is refused otherwise.
    A removal from a cleanup plan that, rebuilt, frees less than 90% of
    what its plan counted (a new hardlink to its files, a cross-seed, a
    torrent using them since) is refused. Titles or seasons a pack backs
    together are queued as one group, the one carrying the pack first:
    each runs only once those before it were removed, and is refused
    otherwise.
    - Exception: "Forget missing torrents" takes torrents whose files are
      gone out of qBittorrent; it deletes no file and records nothing in
      History. It takes only the torrents its window listed, by client
      and hash: one whose files went missing since stays.
26. By hand, the operator may remove anything, even without Overfin: kept,
    unscored, just-added titles and torrents, or ones under their ratio. A
    private tracker's seeding time shows a warning.

### What adding deletes

27. Adding has its own switch (off by default, dry run, on), apart from
    removal's dry run. On, it asks Radarr and Sonarr to add titles, and to
    monitor and search for wished titles they have without their files. It
    deletes in one case only: a series it added itself that stopped
    progressing (no new episode for 7 days, 21 with a download in the
    queue) before its first season was complete is removed from Sonarr
    with its files. Never in dry run, never one tagged `overtide-keep`,
    never one Overtide didn't add, and never while a removal changes the
    files: each waits for the other.
28. Overtide's titles are those adding brought in (tagged `overtide-added` or
    `overtide-requested`).
    - Settling blocked imports has its own switch (off by default, dry run,
      on). On, it only acts on downloads Radarr or Sonarr marked blocked in
      their queues: it has their manual import take some of the download's
      own files (as the torrent client lists them), only to episodes or a
      film without a file, and takes a settled or ignored download out of
      the queue without removing it from the client or blocklisting it.
      Once an hour, it also has Sonarr import again, as a copy, a torrent's
      file holding several episodes that Sonarr filed as the first alone,
      the next without a file: Sonarr replaces that episode's file.
      It deletes nothing itself, and each import waits for a removal under
      way (and a removal for it).

### Files on disk

29. `config.json` holds the admin's password hash and the services' API
    keys and passwords, in clear, as Radarr and Sonarr keep theirs.
    Overtide writes it readable by its own user only (0600), on every save
    (a temporary file, made 0600, renamed over it), and creates its folder
    0700 when it's missing.
30. Overtide's database and its logs are its
    user's alone: their folders 0700, their files 0600, set again at every
    start.
    - Exception: a folder another user owns (the operator's choice) is left
      as it is.
31. The official image runs as a non-root user on distroless, unless
    compose's `user:` makes it root; the Compose file runs it read-only,
    without capabilities, with `no-new-privileges`, its `/tmp` in memory
    (tmpfs, 1 GB) for SQLite's temporary files.

## Reporting a vulnerability

Please report it privately, through this repository's **Security** tab
(*Report a vulnerability*), not in a public issue.
