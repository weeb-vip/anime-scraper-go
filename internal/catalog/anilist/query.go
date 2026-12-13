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
    pageInfo { hasNextPage }
    media(season: $season, seasonYear: $seasonYear, type: $type, sort: ID) { ...media }
  }
}` + mediaFields

const queryUpdated = `query ($type: MediaType, $page: Int, $perPage: Int) {
  Page(page: $page, perPage: $perPage) {
    pageInfo { hasNextPage }
    media(type: $type, sort: UPDATED_AT_DESC) { ...media }
  }
}` + mediaFields
