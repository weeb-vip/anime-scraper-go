# CLAUDE.md

Guidance for Claude Code working in this repository.

## What this is

The Go port of `weeb-vip/anime_scraper` (NestJS + Puppeteer). Same commands,
flags, database writes and progress events, so the same CronJobs, ConfigMaps
and admin-panel triggers can run either. It scrapes MyAnimeList: rankings,
season pages, "just added", anime and manga pages, cast lists, episodes,
characters and voice actors.

Build and test with `GOWORK=off` (the parent `~/weeb-vip` has a `go.work`):

```bash
GOWORK=off go build ./...
GOWORK=off go test ./...
GOWORK=off go test -tags integration ./internal/db/... ./internal/scraper/   # needs Docker
```

## Commands (same as the Node CLI)

```bash
anime-scraper collect -s myanimelist -l 5 -h            # walk the anime ranking, record links
anime-scraper collect manga --headless --pages 100       # walk the manga ranking
anime-scraper scrape new --csite myanimelist --climit 1 --cheadless   # "just added" links
anime-scraper scrape -s myanimelist -n -d 7 -h -l 1      # scrape anime pages (new ones)
anime-scraper scrape -s myanimelist -f urls.json -e exclude.txt
anime-scraper scrape manga --headless                    # every recorded manga link
anime-scraper scrape manga --headless -D main <url>...   # manga metadata only (no characters crawl)
anime-scraper seasonal -s SUMMER_2025 -h -l 1 -D main,episodes
anime-scraper year current -h -l 1
anime-scraper items -h -l 1 <url-or-json>...             # admin-panel retry
anime-scraper deduplicate
anime-scraper validate
anime-scraper migrate up|down                            # new: golang-migrate
anime-scraper sync anilist --season WINTER_2027 [--kind anime|manga] [--ids 5114,21] [--updated-since 7d] [--limit N] [--dry-run]
anime-scraper sync mangadex --updated-since 7d [--ids <uuid>,...] [--limit N] [--dry-run]   # crosswalk: MAL id -> MangaUpdates id
anime-scraper sync mangaupdates [--ids pb8uwds,55099564912] [--limit N] [--dry-run]       # crosswalked works, stalest first
anime-scraper sync anilist --kind manga --all             # every title, by start date windows (past the 5,000 cap)
anime-scraper sync anilist --kind anime --from-catalog [--include-matched]   # our mal_ids via idMal_in
anime-scraper taxonomy load                              # insert missing tags/aliases from tags.yaml
anime-scraper taxonomy retag                             # re-derive media_tag for every title
```

`-h` is `--headless` (help is `--help`). The Node CLI's two-letter flags
`-cs`, `-cl`, `-ch` are rewritten to `--csite`, `--climit`, `--cheadless`.
`-l/--limit` is concurrency, not a cap on items.

## Layout

- `internal/commands/` — cobra CLI; `app.go` is the DI root.
- `internal/scraper/` — one method per scrape; `run.go` builds a run
  (fetcher + crawler + tracker + progress sink).
- `internal/crawler/` — worker pool replacing puppeteer-cluster: FIFO queue,
  3 retries at the back of the queue, 5-minute task timeout, `Permanent`
  errors (404s) not retried.
- `internal/fetch/` — `Fetcher` interface: `BrowserFetcher` (rod, headless
  Chromium, an incognito page per slot, retired with its context after
  `TabUses` loads or any failure), `HTTPFetcher` (plain GET) and
  `AutoFetcher` (GET for `RenderHTML`, Chromium started lazily for the rest);
  `RateLimited` decorator. `FETCH_MODE=auto|browser|http`, default auto.
  `fetch.Options.Render` is what a page needs: each source's loader fills in
  its profile (`myanimelist.PageRender` is `RenderHTML`: every MAL page is
  server-rendered), handlers leave it unset. In the browser a `RenderHTML`
  load runs no script and fetches nothing but the main frame's document;
  it waits on Chrome's load lifecycle event, because rod's `WaitLoad`
  evaluates a script and never returns there. Images are off, renderers'
  JS heaps are capped: the browser once grew to the pod's 4 GiB limit.
- `internal/sources/myanimelist/` — one handler per kind of page; `router.go`
  maps kinds to handlers; `loader.go` loads pages and backs off on MAL's
  heavy-access page and WAF challenge. `parse/` holds pure goquery parsers with fixtures in
  `parse/testdata/`.
- `internal/catalog/` — multi-source catalog: `Source` contract, store
  (source_record, hash skip), matcher (external_id, then crossrefs such as
  AniList's idMal; never by title), merger (field precedence: the
  `field_precedence` table, edited in the admin panel through scraper-api,
  over the compiled defaults in `precedence.go`; read through
  `PrecedenceCache`, refreshed every `PrecedenceTTL` by one caller while
  the rest keep the old lists; read only once a title reaches a merge and
  never inside its transaction (`Merger.withPrecedence`: the tx uses what
  the cache holds, or rolls back, reads, reruns), or a full pool deadlocks;
  a not-ours record never reads them; never read yet = the title fails
  (fast until the backoff passes), never the compiled defaults; bad rows/sources are
  Warned without an item and ignored), `Syncer`.
  `anilist/` is the AniList GraphQL client (rate limited, see client.go) and
  mapping, with recorded responses in `testdata/`. AniList answers no query
  past 5,000 titles (page 100 of 50); `walk.go` stops there and Warns, and
  the full walk (`--all`) splits start-date windows instead. `scrape.go` is
  `ScrapeMerge`: the MAL handlers' way into the same merger (see Rules).
  `httpapi/` is the shared REST client (budget, 429/403 pause, 5xx retry,
  ErrStopRun) used by `mangadex/` and `mangaupdates/`. Both are match-only
  (`catalog.MatchOnly`): a record matching none of our titles is skipped,
  never created. MangaUpdates series carry no MAL/AniList ids; `sync
  mangadex` matches MangaDex manga by their MAL link and links their `mu`
  link as the work's `mangaupdates` external_id (base36 slug decoded to the
  decimal id; old numeric ids, ≤6 digits, are retired; 8+ digits are the
  decimal id), and `sync mangaupdates` syncs those rows. Retired
  external_id rows (`retired_at`) never feed a merge
  (`source_record.ForMedia` skips them); the gone-answer breaker counts
  every gone answer before marking anything. In the merger the row's
  current value stands for its provenance source only while that source
  has a live record (MAL exempt); retiring/removing an id clears the
  source's unlocked provenance. A record whose crossrefs name another
  title links no third-source id (conflict Warn).
- `internal/progress/` — per-item events to NATS JetStream
  (`scrape.runs.<run>.items`). The JSON is a contract with scraper-api's
  `scrape_progress` — change both together. `sync anilist`, `sync mangadex`
  and `sync mangaupdates` send the same events, one item per title (kinds
  `anilist`, `mangadex`, `mangaupdates`; id `<kind>:<source id>`), through
  `catalog.TitleProgress`. A match-only source starts a title's item only
  once it is known to be ours: titles skipped as not ours send no events.
  A sync also sends `run.expected` (`expected`, `more`) when it can say how
  many items the run will have, and only then: it must be a count of items,
  not of records read. AniList from its queries' `pageInfo.total`
  (`anilist/expect.go`, state per discovery on the emitter): `--all` and
  `--year` first count every start-date window, one id a request, split at
  the cap as the walk would (`anilist/count.go`), send the full count, then
  walk the counted windows, correcting the count by what each window held
  (titles added since, or a window that failed part way counting only what
  it handed over); with a `--limit` under the cap, or if a count fails,
  they add each window's total as it is reached, `more` while windows are
  left, and close with `more` false. `--updated-since` sends none; `--ids`
  sends the titles the batch fetch returned. Match-only sources (MangaDex,
  MangaUpdates) send none: they skip records that are not ours, and a fetch
  that fails or answers "gone" is no item. Readers that do not know an
  event type drop it (an older scraper-api logs a Warn per event and folds
  the rest).
- `internal/logger/` — the log line format the admin panel parses
  (`[Scraper] - yy-MM-dd HH:mm:ss\tLEVEL [Service] [item:<id>] msg`). A Warn
  logged during a task makes that item "partial".
- `internal/db/repositories/` — one package per table (entity + Repository
  interface + gorm implementation). Only services use repositories.
- `internal/services/` — anime, work, links (myanimelist_link), scrape_record,
  deduplicate, taxonomy (tag normalisation: source tags -> media_tag through
  tag_alias, the unmapped_tag queue, the tags.yaml loader and `Validate`).
- `internal/taxonomy/` — the tag contract (`Tagger`, `Admin`, key formats);
  `seed/tags.yaml` is loaded insert-only at the start of every run.
  media_tag is derived only by the SQL functions `retag_media`,
  `retag_source_key`, `retag_all` (scraper-api calls them too: keep their
  signatures).
- `db/migrations/` — the schema, idempotent; production's schema was built by
  the Node repo's TypeORM migrations and these are a no-op against it.

## Rules

- MAL's "temporarily restricting connections" page and its AWS WAF challenge
  (HTTP 202, a script setting `window.gokuProps`) are backed off from, never
  submitted or solved. Don't add stealth plugins, fingerprint masking, CAPTCHA
  solving, or header/render changes chosen to dodge the challenge.
- A refusal (either page, a 202, or any error status but 404) pauses every
  worker in the run (`loader.go` `Restriction`, 35s doubling, capped at
  `FETCH_MAX_PAUSE_MINUTES`); 6 in a row stop the run (`crawler.Fatal`) unless
  `FETCH_WAIT_OUT_BLOCKS=true`, which waits any block out. Workers sit out a
  pause at the crawler's `Gate` (`Loader.WaitForPause`), outside the item
  timeout; in wait-out mode a refused page goes straight back to the queue.
  Both fetchers must turn error statuses into `fetch.StatusError`: an error
  page read as an empty one loops the whole queue against MAL.
- Page loads are capped at `FETCH_RPS` per host (default 1/s) across workers.
- Catalog API clients send the plain `httpapi.UserAgent`, keep their
  conservative defaults (AniList 25/min, MangaUpdates 30/min, MangaDex
  60/min) and stop after repeated refusals. MangaDex bans IPs that keep going
  through 429s. Terms: credit MangaUpdates and MangaDex; MangaDex forbids ads
  or paid services on sites using its API. Record test fixtures sparingly.
- Keep log levels as they are: Warn vs Info/Debug changes an item's outcome.
  One deliberate exception: during a MAL scrape, `catalog.Merger` logs
  another source's unreadable stored record at Info, not Warn
  (`QuietUnreadable`, set by `NewScrapeMerge`), because that record's problem
  should not make the MAL item partial. The AniList sync still warns.
- MAL scrapes never write a merged column (anything `catalog.MergedColumns`
  lists) directly: the anime/work services' `UpsertFromMyAnimeList` leaves
  them out of the update and `Deps.Catalog` (`catalog.ScrapeMerge`) merges
  MAL's exact page values by precedence, records provenance, the MAL
  external_id and MAL's source_record. That includes `source_work_id`
  (`mergeSourceWork`). New merged fields go in `fields.go`/`precedence.go`
  (plus a migration adding its `field_precedence` row with `default_sources`;
  changing a default also needs one) and the MAL mapping in
  `sources/myanimelist/catalog.go`. scraper-api mirrors the field/column
  mapping and `RecordValues` for the admin panel's "Fields & sources" view:
  change both together.
- MAL scrapes match rows by id (external_id, the MAL link, mal_id) before
  title; the title fallback only reaches rows with no mal_id, no external_id
  and no link. Don't widen it: a wrong match merges two titles. Check link
  ids with `myanimelist_link.IsRowID`/`RowTarget` before comparing them with a
  uuid column (legacy ids aren't uuids), record MAL links with
  `UpsertByLink`/`RecordByLink` (the name+type fallback rewrites remakes'
  links; `Links.Record` is no longer used by any handler), take the first
  *live* row from `MalIDTargets` (earlier links can name deleted rows), and
  never write a `work.mal_id` or `anime.mal_id` another row holds (both are
  unique; `ClaimMalID`, and `ErrMalIDTaken` falls back to the holder). A
  created row claims its mal_id before the catalog merge, a matched row
  after it; the catalog's create falls back to the holder too, except for
  a retired MAL crossref (created without the mal_id, Warn). Duplicates:
  `docs/anime-mal-id-dedupe/`.
  States the scraper resolves itself (link repointed, mal_id held elsewhere)
  are Info, not Warn.
- A title's catalog write is one transaction (`catalog.TxOn`, set as
  `Pipeline.Tx` and `ScrapeMerge.Tx` in `app.go`, whose `servicesOn` builds
  the per-transaction `catalog.Repos`): the sync of a fetched title (match,
  created row, external_id, columns, field_provenance, tags, source_record),
  a "gone" answer's count and retirement, a merged id's rekey, and each
  `ScrapeMerge.Merge`/`SetField`. A match-only source's checked_at touch
  runs after the title's commit (a Warn if it fails). Inside the closure,
  write through the `Repos` handed to it, never the outer services; its log
  lines are held until the commit (on a rollback only the Warns are
  written), and its summary counts are added only once it committed.
  field_provenance is written in one statement per title (`SetProvenances`).
- A statement whose error a repository recovers from (a unique violation
  answered by re-reading or retrying) goes through `rowsql.Recoverable`
  (`InsertNewSlug` does): inside a transaction it runs in a savepoint,
  otherwise a failed statement aborts the whole transaction (25P02).
- Queued `progress.Data` keys (`url`, `id`, `type`, `seasonYear`, `title`,
  `characterName`, `malCharacterId`, `givenName`, `familyName`, ...) are part of
  the retry contract with scraper-api.
