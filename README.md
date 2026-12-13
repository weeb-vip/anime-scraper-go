# anime-scraper-go

The Go port of [`weeb-vip/anime_scraper`](https://github.com/weeb-vip/anime_scraper)
(NestJS + Puppeteer). It scrapes MyAnimeList (rankings, season pages, "just
added", anime and manga pages, cast lists, episodes, characters and staff) into
Postgres, and publishes a progress event per scraped item to NATS JetStream.

It keeps the Node scraper's commands, flags, environment variables, database
writes and progress events, so the same CronJobs, ConfigMaps and admin-panel
triggers can run either implementation.

On top of the port it adds:

- **A tag taxonomy.** Tags from MyAnimeList, AniList and MangaDex are
  normalised to one canonical tag list through aliases. The starting list is
  [`internal/taxonomy/seed/tags.yaml`](internal/taxonomy/seed/tags.yaml), loaded
  insert-only at the start of every run. Source terms with no alias go to an
  `unmapped_tag` review queue.
- **AniList sync.** `sync anilist` fetches titles from AniList's GraphQL API,
  matches them to existing rows by external id (never by title) and merges
  them field by field. Which source wins each field is defined in one place,
  [`internal/catalog/precedence.go`](internal/catalog/precedence.go).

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
FETCH_MODE=http ./anime-scraper seasonal -s WINTER_2027 -l 1
```

`FETCH_MODE=browser` (the default) needs Chromium. Set
`PUPPETEER_EXECUTABLE_PATH`, or leave it empty and rod finds or downloads one.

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
| `FETCH_MODE` | `browser` | `browser` (headless Chromium via rod) or `http` (plain GET) |
| `FETCH_RPS` | `1` | Page loads per second per host, across all workers; `0` is no cap |
| `FETCH_USER_AGENT` | `weeb-vip-anime-scraper/1.0 (+https://weeb.vip)` | User agent for the http fetcher |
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

`sync anilist` takes exactly one of `--season` (anime only), `--ids` (comma
separated AniList ids) or `--updated-since` (`7d`, `12h`, or a date such as
`2026-12-01`), plus `--kind anime|manga`, `--limit N`, `--dry-run` and
`--per-minute` (default 25, at most 60).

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
  match and its merge), no merged column or provenance is written to the
  matched row: the scrape matches again, now by `external_id`, and writes
  everything (merged columns, links, tags, characters, source work) to that
  title, logging the other row once at Info as a likely duplicate. A row
  the scrape had just created is deleted first. A matched row is kept and
  gives back the MAL identity the first write put on it: its `mal_id` is
  restored to what it was before, so the `external_id` title takes it
  unless the matched row already held it (then it stays, as described for
  `work.mal_id` above), and the MAL link moves on. Only the identity is returned: the other
  non-merged columns that one write put on it (ranking, members, ...) stay
  until its own page is scraped. Anime and manga both do this. If the
  second match still disagrees, that write is undone too and the item
  fails and is retried: a created row is deleted (links naming it are
  detached, each column only where it names that row, and kept as
  unresolved URLs; a row revived under a deleted id a link still names is
  deleted and its links left alone), a matched row gets its `mal_id`
  back, and a MAL link that write moved off another live row is put back
  on it. A `work.mal_id` another work has taken meanwhile is never
  restored: the work is left with none and the reason (the holder) is
  logged at Info. A row counts as created only when this scrape inserted
  it: a work with the MAL id, or an anime revived under a link's deleted
  id, that another worker inserted first is a match and is never deleted.
  A `url_slug` collision (two inserts picking the same free slug) is not
  that: the insert is retried once, and a second collision fails the item
  for the crawler to retry. Merged
  strings are trimmed, as MAL's stored record reads back, so a MAL-owned
  column does not flip between scrape and sync.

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
| `internal/catalog/` | Multi-source catalog: `Source` contract, source records, matcher, field-precedence merger, `Syncer`; `anilist/` is the AniList client |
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
- MyAnimeList's "temporarily restricting site connections" page, or any error
  status other than 404, pauses every worker in the run. The pause starts at
  35 seconds and doubles with each refusal in a row; six in a row stop the run.
- The restriction page is backed off from, never submitted. There is no
  stealth plugin, fingerprint masking or CAPTCHA solving, and none should be
  added.
- The AniList client defaults to 25 requests a minute (under AniList's
  degraded limit of 30, and capped at 60 against the normal 90), lowers its
  rate when `X-RateLimit-Limit` says the budget is smaller, honours
  `Retry-After` on 429, and stops the run on the sixth refusal in a row.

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
