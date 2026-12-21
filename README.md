# anime-scraper-go

The Go port of [`weeb-vip/anime_scraper`](https://github.com/weeb-vip/anime_scraper)
(NestJS + Puppeteer). It scrapes MyAnimeList (rankings, season pages, "just
added", anime and manga pages, cast lists, episodes, characters and staff) into
Postgres, and publishes a progress event per scraped item to NATS JetStream.

It keeps the Node scraper's commands, flags, environment variables, database
writes and progress events, so the same CronJobs, ConfigMaps and admin-panel
triggers can run either implementation.

On top of the port it adds:

- **A tag taxonomy.** Tags from MyAnimeList, AniList, MangaDex and MangaUpdates are
  normalised to one canonical tag list through aliases. The starting list is
  [`internal/taxonomy/seed/tags.yaml`](internal/taxonomy/seed/tags.yaml), loaded
  insert-only at the start of every run. Source terms with no alias go to an
  `unmapped_tag` review queue.
- **AniList sync.** `sync anilist` fetches titles from AniList's GraphQL API,
  matches them to existing rows by external id (never by title) and merges
  them field by field. Which source wins each field is defined in one place,
  [`internal/catalog/precedence.go`](internal/catalog/precedence.go).
- **MangaUpdates sync, through a MangaDex crosswalk.** MangaUpdates series
  carry no MAL or AniList ids, so `sync mangadex` first matches MangaDex manga
  to our works by their MAL link and records each one's MangaUpdates link as
  the work's `mangaupdates` external id. `sync mangaupdates` then fetches
  those series; MangaUpdates is first for a work's publication status,
  volumes and chapters. Neither source ever creates a work or matches by
  title.

## Quick start

Requires Go (see `go.mod`) and Postgres. Build and test with `GOWORK=off`
(the module is often checked out under a parent directory with a `go.work`):

```bash
GOWORK=off go build -o anime-scraper ./cmd/main.go
GOWORK=off go test ./...
GOWORK=off go test -tags integration ./internal/db/... ./internal/scraper/   # needs Docker
```

The integration tests start Postgres in Docker; the end-to-end scraper test
serves MAL from the parsers' saved pages, so nothing hits the real site.

Run locally against a Postgres you control:

```bash
export PGHOST=localhost PGDATABASE=anime PGUSERNAME=postgres PGPASSWORD=...
./anime-scraper migrate up
./anime-scraper seasonal -s WINTER_2027 -l 1
```

Each source says what its pages need (`fetch.Render`): MyAnimeList's are
server-rendered, so with `FETCH_MODE=auto` (the default) every MAL page is a
plain GET and no browser starts. Chromium is started only for a page that asks
for a full render, and `FETCH_MODE=browser` uses it for every page (a
server-rendered page still loads only its document, with scripts off). Either
needs Chromium: set `PUPPETEER_EXECUTABLE_PATH`, or leave it empty and rod
finds or downloads one.

### Configuration

All settings come from the environment (`config/config.go`). The names are the
Node scraper's.

| Variable | Default | Meaning |
| --- | --- | --- |
| `PGHOST` | `localhost` | Postgres host |
| `PGPORT` | `5432` | Postgres port |
| `PGUSERNAME` | `postgres` | Postgres user |
| `PGPASSWORD` | (a local dev value) | Postgres password |
| `PGDATABASE` | `anime` | Database name |
| `PGSSLMODE` | `disable` | Postgres SSL mode |
| `PGMIGRATIONSTABLE` | `anime_scraper_go_migrations` | golang-migrate's bookkeeping table |
| `FETCH_MODE` | `auto` | `auto` (plain GET for server-rendered pages, Chromium only for pages that need it), `browser` (Chromium for every page) or `http` (plain GET for every page) |
| `FETCH_RPS` | `1` | Page loads per second per host, across all workers; `0` is no cap |
| `FETCH_WAIT_OUT_BLOCKS` | `false` | `true`: a run never stops on refusals, it pauses (up to `FETCH_MAX_PAUSE_MINUTES`) and resumes when pages load again |
| `FETCH_MAX_PAUSE_MINUTES` | `30` | Longest single pause after a refusal |
| `FETCH_USER_AGENT` | `weeb-vip-anime-scraper/1.0 (+https://weeb.vip)` | User agent for plain GETs |
| `PUPPETEER_EXECUTABLE_PATH` | (empty) | Chromium binary for the browser fetcher |
| `NATSURL` | (empty) | NATS server for progress events |
| `SCRAPE_RUN` | (empty) | Run id; events go to `<prefix>.<run>.items` |
| `SCRAPE_SUBJECT_PREFIX` | `scrape.runs` | Subject prefix for progress events |
| `SCRAPE_RECORD_FILE` | `scrape_record.txt` | Scraped URLs are appended here so a crawl can resume |
| `LOG_LEVEL` | `debug` | `debug`, `info`, `warn` or `error` |
| `ENV` | `local` | Environment name |

Progress events are off unless both `NATSURL` and `SCRAPE_RUN` are set.

## Commands

`-h` is `--headless`, not help; help is `--help`. `-l/--limit` is concurrency
(pages loaded at once), not a cap on items. The Node CLI's two-letter flags
`-cs`, `-cl` and `-ch` are accepted and rewritten to `--csite`, `--climit` and
`--cheadless`. `-D/--data` takes a comma-separated subset of `main`,
`characters`, `episodes`; `main` is always scraped.

| Command | What it does | Example |
| --- | --- | --- |
| `collect` | Walk MAL's anime ranking and record links to scrape later | `anime-scraper collect -s myanimelist -l 5 -h` |
| `collect manga` | Walk MAL's manga ranking, including unadapted manga (`--pages`, default 1700) | `anime-scraper collect manga --headless --pages 100` |
| `scrape` | Scrape anime pages: every recorded link, only new ones (`-n`, `-d` days), URL arguments, or a JSON file of URLs (`-f`, with `-e` to exclude) | `anime-scraper scrape -s myanimelist -n -d 7 -h -l 1` |
| `scrape new` | Record links from MAL's "just added" pages | `anime-scraper scrape new --csite myanimelist --climit 1 --cheadless` |
| `scrape manga` | Scrape manga pages into works (default: every recorded manga link) | `anime-scraper scrape manga --headless` |
| `seasonal` | Scrape one season's anime (default concurrency 50) | `anime-scraper seasonal -s SUMMER_2025 -h -l 1 -D main,episodes` |
| `year` | Re-scrape every anime airing in a year, or `current` (the default) | `anime-scraper year current -h -l 1` |
| `items` | Scrape specific pages of any kind; each argument is a MAL URL or a JSON object with the URL and its original queue data. This is what an admin-panel retry runs | `anime-scraper items -h -l 1 https://myanimelist.net/anime/5114` |
| `deduplicate` | Deduplicate the data | `anime-scraper deduplicate` |
| `validate` | Report anime with no MyAnimeList link | `anime-scraper validate` |
| `migrate up` / `migrate down` | Apply or roll back the embedded schema migrations | `anime-scraper migrate up` |
| `taxonomy load` | Insert tags and aliases from `tags.yaml` that the database lacks | `anime-scraper taxonomy load` |
| `taxonomy retag` | Re-derive every title's tags from its source tags and the aliases | `anime-scraper taxonomy retag` |
| `backfill-tags` | One-off: record each anime's stored MAL genres as MyAnimeList source tags (`--dry-run`, `--limit`) | `anime-scraper backfill-tags --dry-run` |
| `sync anilist` | Fetch titles from AniList, match and merge them field by field | `anime-scraper sync anilist --season WINTER_2027` |

`sync anilist` takes exactly one of `--season` (anime only), `--year`
(titles that started that year, anime or manga), `--ids` (comma
separated AniList ids), `--updated-since` (`7d`, `12h`, or a date such as
`2026-12-01`), `--all` or `--from-catalog`, plus `--kind anime|manga`,
`--limit N`, `--dry-run` and `--per-minute` (default 25, at most 60). Like a
scrape, it sends a progress event per title (kind `anilist`, id
`anilist:<AniList id>`) when `NATSURL` and `SCRAPE_RUN` are set, so the admin
panel's run page follows it title by title.
`sync mangadex` and `sync mangaupdates` do the same (kinds `mangadex` and
`mangaupdates`, ids `mangadex:<uuid>` and `mangaupdates:<decimal id>`), but
only for titles that are ours: these sources never create, so a record that
matches none of our titles sends no item events at all. It is logged at
Debug and counted in the run's summary line ("N not ours (skipped)"). A title
that fails before the sync knows whether it is ours is still reported, as
failed.

AniList answers no query past 5,000 titles: page 100 of 50 is the last one
(page 101 is a 400, "Page depth exceeds maximum allowed for API requests
(5000 entries)"), and `pageInfo.total` reads 5000 for any large set. A walk
never asks past page 100, and treats a full page 100 as the cap whatever
`hasNextPage` says. So:

- `--updated-since` and `--season` stop at 5,000 and log a Warn saying the
  rest were not synced. A weekly `--updated-since 8d` stays far below it; an
  old date such as `1970-01-01` does not, and walks only the 5,000 most
  recently updated titles. Use `--all` for that.
- `--all` walks every title of `--kind`: first those with no start date (a
  `startDate: null` query; fewer than 4,950 of each kind), then by start
  date, one window per year from 1940 (one window before, with no lower
  bound, and one after the next few years, with no upper bound), in id
  order. A window that reaches the cap is walked again as
  its months, a month as its days (each with its "unknown month/day" dates,
  which AniList stores as `YYYY0000`/`YYYYMM00`); titles already synced in
  the run are skipped. Only a single date with more than 5,000 titles would
  be left short, with a Warn.
- `--year 2027` walks one of `--all`'s yearly start-date windows, split
  the same way past the cap. Titles with no start date, or whose year
  AniList does not know, are in no year.
- `--from-catalog` looks up our own titles by their `mal_id` through
  AniList's `idMal_in`, 50 a request: by default only titles not yet matched
  to AniList, with `--include-matched` all of them. It reaches titles
  whatever their dates, and logs how many MAL ids AniList has no title for.

A title AniList returns that cannot be read or mapped is logged (Warn, with
its AniList id or page position) and passed over. In `--all` and `--from-catalog`, a page whose
query still fails after the client's retries skips the rest of its window or
batch (Warn) and the walk goes on; refusals (429/403) still stop the run as
before. Titles left out by the cap (an `--updated-since` or `--season` walk
that reached it, the no-start-date pass, a single date past it) count too.
Either way the run ends with a Warn listing what was left out and exits
non-zero; rerunning the same sync picks it up (unchanged titles are
skipped).

### MAL scrapes and the catalog

A MAL anime or manga scrape is one source in the multi-source catalog, not
the owner of the row:

- **Matching by id.** The row is found by the MAL id first: the
  `external_id` row for `myanimelist`, then the recorded MAL link (exact URL,
  then the oldest link for the same id whose row exists, the order the
  AniList sync's matcher uses too), then `mal_id`. Only when none of those
  exists does the old title match run, and then only against rows nothing
  identifies (no `mal_id`, no `external_id`, no anime link): rows the Node
  scraper wrote before it kept MAL ids. Works were never matched by title.
  Link ids that are not uuids (legacy rows) name no row; a legacy link whose
  `record_id` is empty or junk, or whose `anime_id` names another row, is
  rewritten on the next scrape. When `external_id`
  and the link name different live rows, `external_id` wins and the link is
  repointed (logged at Info with the other row's id: a likely duplicate).
  Every link a MAL handler records (listings, seasons, the page's own link,
  source works, authors) is keyed on its URL, then for anime and manga on the
  same MAL id under another slug form (that row moves to the new URL); staff
  links likewise on the `/people/<id>` number. Never on name: remakes and
  people share names. A link's MAL id finds the first recorded
  link whose row still exists; the anime page resolves its source manga, and
  the manga page its adaptations, that way when the exact href has no live
  row.
  `work.mal_id` is unique: when the work matched by `external_id` or link is
  not the one holding the MAL id, the scrape updates it without `mal_id` and
  logs the holder at Info, rather than failing on the index.
- **Merged columns follow precedence.** The columns in
  `internal/catalog/precedence.go` (titles, synopsis, dates, status,
  episodes/duration, chapters/volumes, image, the anime's source work) are not
  written straight from the page. MAL's values compete with every other
  source's stored record through the same merger the AniList sync uses: a
  locked column is never touched, a column whose list puts another source
  first stays theirs unless that source's record is stale (90 days), and
  `field_provenance` names MAL wherever it wins. Everything else (rank,
  rating, genres, studios, broadcast, authors, characters, episodes lists...)
  is written as before.
- **MAL's record is kept** in `source_record` (`myanimelist`, the MAL id), so
  MAL goes stale like any source and an AniList sync still knows MAL's values
  for columns MAL does not own. The external_id row for the MAL id is
  recorded on every scrape (`matched_by = source`). An existing row is only
  repointed when the title it names has been deleted; when it names another
  live title (another worker or a sync recorded it between this scrape's
  match and its merge), the scrape writes nothing more and the item fails;
  its retry matches that title by `external_id` first. A row this scrape
  created is deleted (its MAL link moves to that title); a matched row is
  left as it is. `mal_id` is written only after the merge confirms the
  title, so a matched row never takes the MAL id, and a work this scrape
  may yet delete cannot be found by `mal_id` meanwhile. The page's other
  non-merged columns (ranking, members, ...) are written before the merge
  and stay on a matched row until its own page is scraped. A row counts as
  created only when this scrape inserted it; a `url_slug` collision (two
  inserts picking the same free slug) is retried once, then fails the item.
  Until the merge confirms a row this scrape created and it has its
  `mal_id`, any failure (the merge's error, a timeout) deletes it, so no
  row is left that nothing finds; a new work whose MAL id another work
  took meanwhile is deleted too and the item fails (the retry matches the
  holder). A matched row is updated, never re-inserted: one deleted
  between the match and the write fails the item, and the retry matches
  again.
  Merged strings are trimmed, as MAL's stored record reads back, so a
  MAL-owned column does not flip between scrape and sync.

| Command | What it does | Example |
| --- | --- | --- |
| `sync mangadex` | Match MangaDex manga to our works by MAL id; record their MangaUpdates ids and MangaDex tags | `anime-scraper sync mangadex --updated-since 2018-01-01` |
| `sync mangaupdates` | Fetch the crosswalked MangaUpdates series and merge status, volumes, chapters and genres | `anime-scraper sync mangaupdates --limit 500` |

`sync mangadex` takes exactly one of `--ids` (MangaDex manga UUIDs) or
`--updated-since` (a window or a date; `2018-01-01` walks all of MangaDex,
about a thousand requests of 100 manga), plus `--limit`, `--max-read`,
`--dry-run` and `--per-minute` (default 60, at most 120). Manga whose MAL id
is not one of ours are skipped, not created. For both manga syncs `--limit N`
stops after N titles that are ours (records that are not ours do not count),
and `--max-read N` stops after reading N records, ours or not.

`sync mangaupdates` with no `--ids` syncs every work that has a
`mangaupdates` external id, least recently tried first (`--limit N` takes the
N least recently tried). Every try is recorded in `external_id.checked_at`,
whether the series was stored, unchanged or could not be fetched, so
`--limit` walks on through the crosswalk run after run. Rows whose work was deleted, and retired
rows, are not synced. A fetch that fails counts as a failed title (the run
exits non-zero). A series MangaUpdates answers 404 for with an empty body
(its answer for a missing series, observed 2026-12-13: 404, `text/html`, no
content) is not dropped at once: the answer is counted (`gone_count`) and
only a second one in a row retires the row; a successful fetch in between
resets the count. Retiring is soft (`retired_at`): the row stays as a
marker, so `sync mangadex` never links that id again, and its stored
record no longer feeds the work's merge. A 404 with any body
(an HTML error page from another host or a CDN, a JSON error) is a failed
try. Every "gone" answer, the first ones too, counts toward a breaker
checked before anything is marked: the fifth in a row, or one that takes
them past a tenth of at least 20 tries, stops the run unmarked. A source
that suddenly says everything is gone is more likely broken, and an
outage answering 404 for everything marks a few ids once and retires none.
A series MangaUpdates merged into another answers as that one: the
crosswalk row moves to the new id (Info); when the new id has a row
already (live or retired), the old row is retired as its duplicate
(Info); with no row for the old id (`--ids` naming one never linked)
there is nothing to move. The answer is synced as the new id either way.
`--ids` takes series ids (`55099564912`), URL slugs
(`pb8uwds`) or series URLs; MangaUpdates' old numeric ids are retired and
refused. There is no `--updated-since`: the API has no "changed since"
listing for series. `--per-minute` defaults to 30 (at most 60).

How the crosswalk works, and what each source contributes:

- `sync mangadex --updated-since` pages by key: each page starts at the
  last `updatedAt` the previous one reached, so a manga updated during the
  walk cannot push others out of it (offset paging would); only when a
  whole page shares one instant does it page by offset within that instant.
  A manga that does not map fails alone (Warn, counted failed) and the walk
  carries on; MangaDex's `[]` for an empty localised string is read as
  empty.
- MangaDex `attributes.links` gives `mal` and `mu` (each read on its own; a
  value that is not a string is skipped). The `mu` value is the website's
  base36 slug (`pb8uwds`), decoded to the decimal series id the API takes.
  Old entries still hold retired numeric ids (all digits, up to six): those
  are refused (Debug), never decoded as slugs, and give no crosswalk. A
  value of eight or more digits is taken as the decimal series id itself
  (a slug is at most seven characters). MangaDex's `al` link is not
  used: AniList ids come from AniList's own `idMal`.
- A crossref into a third source (not MAL) that matches nothing yet is linked
  to the title the record matched (`external_id.matched_by = 'crossref'`);
  existing rows are never repointed and disagreements are logged as
  conflicts. A work has at most one id per third source: when the MangaDex
  manga that gave a work its MangaUpdates id now names another (its link
  was edited) and no other stored record of the work still names the old
  one, the new id replaces the old (Info); when a different MangaDex
  manga names a different id for that work, it is a conflict (Warn) and the
  work keeps its id. When any of a record's crossrefs names another title
  (its MAL link moved to a different work), none of its third-source ids
  is linked or replaces one: that is logged in the same conflict Warn.
- A source whose id on a title is retired or removed stops supplying it:
  its stored record is not merged, the row's current value no longer stands
  for it (so MangaUpdates, first for a work's status, cannot win forever
  with its last value), and retiring or removing the id deletes that
  source's unlocked `field_provenance` rows on the title, unless another
  live id of the source remains. MAL is exempt from the first rule: the MAL
  scraper writes its own values, and older titles have no MAL record.
- MangaUpdates' status line ("27 Volumes (Complete)") gives the status
  (whole words: "Incomplete" gives no status rather than a guess; only the
  count, unit and first bracket at the start count, and a bare "Complete" or
  "Ongoing" line works too) and the
  volume count (chapters only when the line counts chapters). Its
  `latest_chapter` follows scanlation releases across editions and is not
  used. Genres become source tags (`genre:<name>`); its user-voted categories
  are not mapped.

`-s anidb` is accepted for compatibility but does nothing; the Node scraper's
AniDB path never stored anything either.

## Architecture

```mermaid
flowchart LR
  cli[commands] --> scraper
  cli --> catalog
  cli --> taxsvc[services/taxonomy]
  scraper --> crawler --> loader[sources/myanimelist loader] --> fetch
  loader --> parse[sources/myanimelist/parse]
  scraper --> services
  scraper --> progress --> nats[(NATS JetStream)]
  catalog --> anilist[catalog/anilist] --> api[AniList GraphQL]
  catalog --> mangadex[catalog/mangadex] --> mdapi[MangaDex API]
  catalog --> mangaupdates[catalog/mangaupdates] --> muapi[MangaUpdates API]
  catalog --> services
  services --> repos[db/repositories] --> pg[(Postgres)]
  taxsvc --> repos
```

| Path | Role |
| --- | --- |
| `cmd/main.go` | Entry point |
| `internal/commands/` | Cobra CLI; `app.go` wires database, repositories, services and scraper |
| `internal/scraper/` | One method per kind of scrape; `run.go` builds a run (fetcher, crawler, tracker, progress sink) |
| `internal/crawler/` | Worker pool: FIFO queue, 3 retries at the back of the queue, 5-minute task timeout, 404s not retried |
| `internal/fetch/` | `Fetcher` interface: `BrowserFetcher` (rod, headless Chromium) and `HTTPFetcher`, wrapped in a per-host rate limiter |
| `internal/sources/myanimelist/` | One handler per kind of MAL page; `loader.go` loads pages and backs off; `parse/` holds pure goquery parsers with fixtures |
| `internal/progress/` | Per-item events to NATS JetStream; the JSON is a contract with scraper-api |
| `internal/services/` | Anime, work (manga), links, scrape record, deduplicate, catalog data and taxonomy services. Only services use repositories |
| `internal/db/repositories/` | One package per table: entity, repository interface, gorm implementation |
| `internal/taxonomy/` | The tag contract and key formats; `seed/tags.yaml` and the source term lists it was built from |
| `internal/catalog/` | Multi-source catalog: `Source` contract, source records, matcher, field-precedence merger, `Syncer`; `anilist/` is the AniList client; `mangadex/` and `mangaupdates/` the crosswalk and MangaUpdates sources over `httpapi/` (shared REST client with back-off) |
| `db/migrations/` | The schema, as idempotent golang-migrate migrations embedded in the binary |

The migrations reproduce the schema the Node scraper's TypeORM migrations
built and are written to be idempotent, so on a database TypeORM already
migrated they only record themselves in `PGMIGRATIONSTABLE`.

Title tags (`media_tag`) are only ever derived by the SQL functions
`retag_media`, `retag_source_key` and `retag_all`, from source tags and
`tag_alias`.

## Being a good citizen

The scraper is meant to be gentle with the sites it reads:

- Page loads are capped at `FETCH_RPS` per host (default one a second), shared
  across all workers.
- MyAnimeList's "temporarily restricting site connections" page, its AWS WAF
  challenge (HTTP 202), or any error status other than 404, pauses every
  worker in the run. The pause starts at 35 seconds and doubles with each
  refusal in a row, up to `FETCH_MAX_PAUSE_MINUTES`; six in a row stop the
  run, unless `FETCH_WAIT_OUT_BLOCKS=true`, in which case the run keeps
  waiting and resumes when pages load again. Workers wait between items, so
  a long pause fails no item.
- The restriction page and the challenge are backed off from, never
  submitted or solved. There is no stealth plugin, fingerprint masking or
  CAPTCHA solving, and none should be added.
- The AniList client defaults to 25 requests a minute (under AniList's
  degraded limit of 30, and capped at 60 against the normal 90), lowers its
  rate when `X-RateLimit-Limit` says the budget is smaller, honours
  `Retry-After` on 429, and stops the run on the sixth refusal in a row.
- MangaUpdates publishes no numeric limit; its terms ask for "reasonable
  spacing between requests" and caching, and that MangaUpdates is credited.
  The client defaults to 30 requests a minute, one at a time, and
  `source_record` is the cache: series are only refetched when a sync asks.
- MangaDex guarantees about 5 requests a second per IP, bans IPs that keep
  going through 429s, requires a real User-Agent, and its Acceptable Usage
  Policy requires crediting MangaDex and forbids ads or paid services on
  sites using its API. The client defaults to one request a second.
- Both send a plain `User-Agent` naming this project, pause every caller on
  429/403 (honouring `Retry-After` / `X-RateLimit-Retry-After`), retry 5xx
  with a doubling wait, and stop the run on the sixth refusal in a row.
- A sync's time goes on merging, not on requests: production synced about
  5,000 titles in 42 minutes (roughly half a second a title), of which the
  100 requests take 4 minutes at 25 a minute. Expect a first `--all` to take
  about 3 hours for anime (~20,000 titles, ~500 requests) and most of a day
  for manga (100,000+ titles, ~2,100 requests). A first `--from-catalog` is
  ~240 requests for 12,000 anime and ~1,650 for 82,000 works, plus the merge
  of each title AniList has. Later runs skip titles whose AniList record is
  unchanged.

## Deployment

The Docker image (Go binary plus Alpine's Chromium, under tini) is
`harbor.floret.dev/weeb-vip/anime-scraper-go`. On every push to `main`, CI runs
`go vet` and `go test -race`, builds the image, and semantic-release cuts a
version from the conventional-commit history and pushes the versioned and
`latest` tags. PR titles must follow Conventional Commits, since the squash
commit takes the PR title.

A release bumps the image tag in a GitOps repository, where the scraper runs as
Kubernetes CronJobs (for example a weekly `scrape new` + `scrape -n` pass, a
`year current` re-scrape, and a weekly `sync anilist --updated-since 8d` for
anime then manga). Each sync first runs `anime-scraper migrate up` as a
Job with the same image, so a release's schema is in place before its first
scrape.

A full AniList sync is not `--updated-since` with an old date (that stops at
5,000 titles). Run, as one-off Jobs or a monthly CronJob, with an
`activeDeadlineSeconds` that allows for the times above:

```bash
anime-scraper sync anilist --kind anime --all
anime-scraper sync anilist --kind manga --all
# and/or, to match every title we already have whatever AniList's cap does:
anime-scraper sync anilist --kind anime --from-catalog
anime-scraper sync anilist --kind manga --from-catalog
```
