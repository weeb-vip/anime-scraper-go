# anime dedupe: 19 mal_ids with two anime rows

Snapshot of production taken 2026-12-13/14 (read-only). `merge.sql` (in this directory) has since been run in production: 0 duplicate mal_id groups remain, and the RDS `weeb` copy was cleaned (no user data named a loser; only orphan character-link and tag rows, deleted). This is the procedure migration `1797177600004_anime_mal_id_unique` points to when it finds duplicates.

## Root cause

The Node scraper (`weeb-vip/anime_scraper`, `upsertAnimeWithMyAnimeListLink`) matched an anime only by the exact MAL URL. When MAL changed a title's slug (for example `Hikari_no_Kaze_no_Arma` became `Hikari_no_Kaze_no_Ama`), the URL was new, so it inserted a second row with the same mal_id and a new link.

- **Dec 12 rows:** the four rows from 2026-12-12 12:15–12:20 UTC came from the admin panel's seasonal jobs `scrape-seasonal-20261212-121304-667b` (WINTER_2027) and `-121809-9dca` (SPRING_2027). Both ran `anime_scraper:1.25.0` (Node). At that time scraper-api copied the `anime-scraper` CronJob, which was still on the Node image.
- **Older rows:** the remaining newer rows came from the weekly Node CronJob (Monday 00:1x) and the Aug 29–31 bulk runs.
- **Switch to Go:** weeb-argocd#162 (2026-12-13 14:31 UTC) moved the CronJobs to anime-scraper-go. No duplicate row has been created since then.
- **Go path:** the Go scrape matches by external_id, then link, then mal_id. It still had two holes: it could write a mal_id that another row held onto a row matched by link or external_id, and it had a create race. The PR closes both and adds the unique index.

## Pairs

Keeper = the older row in every merged pair. Moves are the result of the dry run on a local copy (production schema plus these rows).

| mal_id | keeper (id, title) | loser (id, title) | verdict | moved to keeper / dropped |
|---|---|---|---|---|
| 2515 | 383e5127 Case Closed: The Target is Kogoro! … (AniList 2515, ext ids) | 7c02c4c6 Detective Conan OVA 05: The Target is Kogoro … | duplicate (same OVA, same date and native title) | mal link 1; source tags 3 dropped (keeper has them) |
| 2961 | cae27d71 Digimon Adventure (Movie) (AniList 2961) | a44cc9e7 Digimon: The Movie | duplicate (both are the 1999-03-06 film, MAL 2961; old slug `Digimon_Adventure_Movie`) | mal link 1; source tags 3 dropped |
| **17419** | 9c07f1b8 Dog Days' Specials (2012, 13 eps, MAL link 17419) | e753ff3b Dog Days'' Specials (2015, 12 eps, no link, no ext ids) | **NOT a duplicate: wrong mal_id.** Two different series. Plan: **clear e753ff3b.mal_id** and merge nothing. MAL /anime/17419 now returns 404, so check manually which entry 17419 was. Link 7126 `…/anime/35063/Dog_Days_Specials` (no target) may be the 2015 specials' real id. | mal_id cleared on e753ff3b |
| 50405 | ab6bbee9 Legend of Exorcism 3rd Season | f753e666 Legend of Exorcism 3rd Season | duplicate (AniList 137296 = Tianbao Fuyao Lu 3) | mal link 1; source tags 5 dropped |
| 60525 | 79eca087 The Unwanted Undead Adventurer Season 2 (AniList 185543) | aeb3e044 (same title; created 2026-12-12) | duplicate | season 1; mal link 1; source tags 3 dropped |
| 60555 | cc6bb35c Ramen Akaneko Season 2 (AniList 185699) | f0685654 (same; created 2026-12-12) | duplicate | thetvdb_link 1 (443733), thetvdbid filled; mal link 1; 1 season dropped (keeper has it) |
| 61324 | 45545121 BanG Dream! It's MyGO!!!!! / Ave Mujica (AniList 189121) | 9abdd3f2 BanG Dream! MyGO!!!!! / Ave Mujica (created 2026-12-12) | duplicate | thetvdb_link 1 (486195), thetvdbid filled; mal link 1; 1 season dropped |
| 61461 | 0ca093f3 Tenkaichi: Nihon Saikyou Bugeisha Ketteisen | 4746b134 Tenkaichi: The Greatest Warrior Under the Rising Sun (created 2026-12-12) | duplicate (the AniList 193296 English title) | season 1; mal link 1 |
| 63381 | b34a3abb Now That I Can Control Reality with a Mouse Cursor… (tvdb 473125) | b6749c87 (same) | duplicate | legacy characters 4; mal link 1; 4 character links dropped (keeper has them) |
| 63912 | 0c060f74 How Not to Summon a Demon Lord Season 3 | 010ec299 How Not to Summon a Demon Lord Ult | duplicate: MAL renamed the same entry. AniList 210483 (idMal 63912) is "…Dorei Majutsu ULT"; same native base title (第3期 became ULT). The next scrape updates the keeper's title. | characters 3, char links 3; mal link 1; source tags 5 dropped |
| 63960 | af2758cd Hidan no Aria (Shinsaku Short Anime) | 0dd8a580 Aria the Scarlet Ammo: Corto | duplicate: the announced short became "Corto" (AniList 220167, idMal 63960) | legacy characters 9; start_date filled; mal link 1; source tags 4 dropped |
| 64266 | 498494a0 Takopii no Genzai: Arigatou, Mata Ashita (AniList 212539) | 31d47784 (same; slug `…Movie_…`) | duplicate | characters 5, char links 5; mal link 1; source tags 2 dropped |
| 64317 | 384cdca2 Paradox Live the Animation Movie | e6617c9f Paradox Live the Movie | duplicate: MAL retitled the entry (no AniList entry) | characters 17, char links 17; start_date filled; mal link 1; source tags 2 dropped |
| 64441 | 89445c1b Kanan-sama wa Akumade Choroi 2nd Season (AniList 213363) | b4b13913 Mistress Kanan is Devilishly Easy Season 2 | duplicate (same native "2 EASY") | legacy characters 16; start_date filled; mal link 1; source tags 4 dropped |
| 64463 | fc36722a Classroom of the Elite 5th Season | 821e2617 Classroom of the Elite 5th Season: Second Year Second Semester Part 1 | duplicate: same MAL entry, retitled. AniList 213477 (idMal 64463) is "5th Season 2-nensei-hen Ni Gakki - Zenhan". | legacy characters 14; start_date filled; mal link 1; source tags 2 dropped |
| 64541 | 14aad46c Aikatsu Stars!: Shinshin no Progress | e7d7f3ad Aikatsu Stars!: Hoshiboshi no Progress | duplicate: romanization of 星々 changed. AniList 213814 says "Hoshiboshi". | mal link 1 |
| 64694 | 87792fa8 Senren＊Banka | 0b1ece6c Senren*Banka | duplicate (AniList 214484; the date moved from 2027-01 to 2027-04, and the next scrape updates the keeper) | season 1; characters 4, char links 4; mal link 1 |
| 64823 | b3437dd4 Kajitsu The Animation | af67aea3 Kajitsu The Animation | duplicate (AniList 215527) | mal link 1 |
| 65182 | 4dbfe726 Hikari no Kaze no Arma | 1d22d389 Ama of the Light Wind | duplicate: MAL corrected "Arma" to "Ama" (same native 光の風のアーマ, 1992 film) | mal link 1 |

The 18 merged pairs have no `anime_episodes`, `external_id`, `field_provenance` or `unmapped_tag` rows on any loser. The script still handles those tables.

## Dry run (local Postgres 15)

The local database was loaded from `pg_dump --schema-only` of production plus every row naming the 38 ids, exported read-only with `COPY (SELECT ...) TO STDOUT` (the dump holds production data and is not committed).

| table | before | after |
|---|---|---|
| anime | 38 | 20 (18 losers deleted, 1 mal_id cleared) |
| duplicate mal_id groups | 19 | 0 |
| anime_seasons | 7 | 5 |
| anime_character | 126 | 126 (72 moved) |
| anime_character_anime_link | 87 | 83 (29 moved, 4 dropped) |
| media_source_tag | 157 | 124 (33 dropped as already on the keeper) |
| media_tag | 145 | 112 (loser rows dropped, keepers re-derived) |
| myanimelist_link | 38 | 38 (18 moved) |
| thetvdb_link | 4 | 4 (2 moved) |
| external_id, field_provenance | 14, 65 | unchanged (all on keepers) |

- **Verify block:** passed.
- **Migration after the merge:** `1797177600004_anime_mal_id_unique.up.sql` then succeeds.
- **Migration before the merge:** it fails and lists all 19 mal_ids.
- **Second run of merge.sql:** it stops at the precondition check ("plan is stale").

## Order of operations (production)

1. Pause `anime-scraper`, `anime-scraper-yearly` and `anime-scraper-anilist-sync`, and make sure no admin-panel scrape is running. **Do not deploy anime-scraper-go with migration 1797177600004 yet.** Its migration job (and the migrate-before-sync step) would fail and leave golang-migrate marked dirty.
2. **RDS `weeb` (before step 3):**
   - Delete `episodes` rows whose `anime_id` is a loser. thetvdb-enrichment writes these; they have no source row, so no CDC event ever moves them. `episodes.anime_id` has an FK to `anime(id)` with no ON DELETE, so anime-sync's delete of the loser would fail, and that failure is swallowed (`NoErrorOnDelete`). The loser would then stay in `weeb.anime` and in Algolia.
   - Also do these:
     - **`user_anime`:** repoint `anime_id` from loser to keeper, then dedupe by (user_id, anime_id). No unique key exists, but list-service expects one row.
     - **`user_anime_episode`:** repoint with conflict handling. There is a partial UNIQUE on (user_id, anime_id, episode_number) WHERE deleted_at IS NULL.
     - **`anime_schedule`, `anime_streaming_platform`, `episode_air_time`:** delete the loser's rows. These have unique keys, and animeschedule-sync refills the keeper.
     - **Repoint:** `anime_relations` (both columns), `anime_news.anime_id`, `anime_fanart.anime_id`, and optionally `activities.anime_id`.
   - First run a read-only count of the loser ids in each of these tables; the counts were not checked as part of this work.
3. Run `merge.sql` against the scraper DB `anime` in one session. Debezium then emits:
   - updates for the moved `anime_seasons`, `anime_character` and `anime_character_anime_link` rows; the consumers upsert by id;
   - deletes plus creates for `media_tag`;
   - deletes for the loser `anime` rows; anime-sync deletes the copy and the Algolia object (objectID = anime.id).
   - `myanimelist_link` and `thetvdb_link` are not captured, which is fine.
4. Check that `SELECT id FROM anime WHERE id IN (<losers>)` in RDS `weeb` returns nothing, and run algolia-sync `reconcile` as a safety net.
5. Re-trigger TheTVDB enrichment for the keepers of 60555 and 61324 (their links moved) through scraper-api's link service, so `weeb.episodes` is rebuilt on the keeper.
6. Deploy anime-scraper-go with the PR: the migration adds `IDX_anime_mal_id_unique`. Resume the CronJobs.
7. Optional: rescrape the 18 MAL URLs (admin panel → items) so the keepers pick up MAL's current titles and slugs. Losers' `url_slug` URLs will 404 from now on.

## Other services that hold anime ids

- **Algolia:** objectID = anime.id. The loser's CDC delete removes it, as long as the RDS episodes cleanup in step 2 is done first. `reconcile` is the backstop.
- **scraper-api:** `thetvdb_link` is in the same DB. merge.sql moves it. `scrape_run_item` holds only historical ids in `data`; none of these ids appear there.
- **character-staff-sync:** upserts by id (moved rows follow) and hard-deletes on delete.
- **image-sync:** bucket objects keyed by anime id. The loser's objects are orphaned, which is harmless.
- **notifications, news-ingest, list-service, animeschedule-sync, anime-api `anime_relations`:** these are not CDC'd, so step 2 covers them.
- **weeb-frontend:** only a TTL'd localStorage dedupe list. Harmless.
