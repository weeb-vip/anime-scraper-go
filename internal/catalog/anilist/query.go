package anilist

// mediaFields is every field the mapping reads. Kept in one fragment so the
// single, batch and discovery queries return the same shape (and the same
// payload is hashed whichever query fetched it).
const mediaFields = `
fragment media on Media {
  id
  idMal
  type
  format
  status(version: 2)
  countryOfOrigin
  isAdult
  siteUrl
  updatedAt
  season
  seasonYear
  title { romaji english native }
  synonyms
  description(asHtml: false)
  startDate { year month day }
  endDate { year month day }
  episodes
  duration
  chapters
  volumes
  coverImage { extraLarge large }
  averageScore
  popularity
  genres
  tags { id name rank isMediaSpoiler isGeneralSpoiler }
  relations { edges { relationType(version: 2) node { id idMal type } } }
}`

const queryMedia = `query ($id: Int, $type: MediaType) {
  Media(id: $id, type: $type) { ...media }
}` + mediaFields

const queryByIDs = `query ($ids: [Int], $type: MediaType, $perPage: Int) {
  Page(page: 1, perPage: $perPage) {
    media(id_in: $ids, type: $type) { ...media }
  }
}` + mediaFields

const querySeason = `query ($season: MediaSeason, $seasonYear: Int, $type: MediaType, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage total }
    media(season: $season, seasonYear: $seasonYear, type: $type, sort: ID) { ...media }
  }
}` + mediaFields

const queryUpdated = `query ($type: MediaType, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage total }
    media(type: $type, sort: UPDATED_AT_DESC) { ...media }
  }
}` + mediaFields

// queryStartDates is one window of the full walk: titles whose fuzzy start
// date (YYYYMMDD, 0 for an unknown month or day) is strictly between
// $greater and $lesser, in id order so the pages are stable. The first
// window has no lower bound and the last no upper one: the filter is left
// out rather than sent as an out-of-range date.
func queryStartDates(greater, lesser bool) string {
	params, filters := "", ""
	if greater {
		params += ", $greater: FuzzyDateInt"
		filters += ", startDate_greater: $greater"
	}
	if lesser {
		params += ", $lesser: FuzzyDateInt"
		filters += ", startDate_lesser: $lesser"
	}
	return `query ($type: MediaType` + params + `, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage total }
    media(type: $type` + filters + `, sort: ID) { ...media }
  }
}` + mediaFields
}

// queryNoStartDate is the titles with no start date at all. AniList filters
// on an explicit startDate: null (as a literal or a null variable; checked
// 2026-12-13, testdata/no_start_date_anime_p1.json): it is not read as "no
// filter". Under 4,950 anime and 4,950 manga have none (page 100 was empty).
const queryNoStartDate = `query ($type: MediaType, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage total }
    media(type: $type, startDate: null, sort: ID) { ...media }
  }
}` + mediaFields

// queryByMalIDs is the titles AniList cross-references to these MAL ids.
// Paged: AniList can have two titles for one MAL id.
const queryByMalIDs = `query ($malIDs: [Int], $type: MediaType, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage total }
    media(idMal_in: $malIDs, type: $type, sort: ID) { ...media }
  }
}` + mediaFields
