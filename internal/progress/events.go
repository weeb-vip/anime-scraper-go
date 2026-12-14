// Package progress reports what the scraper does with each page it loads.
//
// A run never knows its whole list up front -- every page it scrapes can queue
// more behind it -- so the only way to show the list is to report each item as
// it is queued, started, finished and failed. Events go to NATS JetStream on
// scrape.runs.<run>.items; scraper-api folds them into a per-run snapshot.
//
// Keep this in step with scraper-api's internal/services/scrape_progress
// (event.go) and the Node scraper's progress.types.ts: the JSON is the
// contract, field for field. V is bumped on any change a reader must know.
package progress

// EventVersion is the v field of every event.
const EventVersion = 1

// Kind is what kind of page an item is: one per handler, so the admin panel
// can group a run's work the way the scraper does it.
type Kind string

const (
	KindSeason    Kind = "season"     // a MAL season page; queues its anime
	KindAnime     Kind = "anime"      // an anime page; queues its cast list and episode list
	KindCast      Kind = "cast"       // an anime's characters & staff page
	KindEpisodes  Kind = "episodes"   // an anime's episode list
	KindCharacter Kind = "character"  // a character profile
	KindPerson    Kind = "person"     // a voice actor profile
	KindManga     Kind = "manga"      // a manga page; queues its character list
	KindMangaCast Kind = "manga_cast" // a manga's characters page
	KindListing   Kind = "listing"    // a ranking or "just added" page read by collect
	KindAniList   Kind = "anilist"    // a title synced from AniList (sync anilist); not retried as items
	// KindMangaDex and KindMangaUpdates are titles synced from those sources
	// (sync mangadex, sync mangaupdates); like AniList's, not retried as items.
	KindMangaDex     Kind = "mangadex"
	KindMangaUpdates Kind = "mangaupdates"
	KindPage         Kind = "page" // anything not recognised above
)

// FailureClass buckets an error for the admin panel.
type FailureClass string

const (
	FailureTimeout  FailureClass = "timeout"
	FailureParse    FailureClass = "parse"
	FailureSession  FailureClass = "session"
	FailureDatabase FailureClass = "database"
	FailureOther    FailureClass = "other"
)

// Event is any of the event structs below; each carries Base.
type Event interface {
	base() *Base
}

// Base is the envelope every event shares.
type Base struct {
	V   int    `json:"v"`
	Ev  string `json:"ev"`
	Run string `json:"run"`
	// Seq is per run and strictly increasing: the order events were emitted,
	// across every process of the run (it starts from the clock in
	// microseconds; see seqBase), not from 1.
	Seq int64 `json:"seq"`
	// Ts is milliseconds since the epoch.
	Ts int64 `json:"ts"`
}

func (b *Base) base() *Base { return b }

type RunStarted struct {
	Base
	Command string `json:"command"`
	Workers int    `json:"workers"`
}

type ItemQueued struct {
	Base
	ID   string `json:"id"`
	Kind Kind   `json:"kind"`
	// Parent is the item whose handler queued this one; null for the first batch.
	Parent      *string `json:"parent"`
	Label       string  `json:"label"`
	URL         string  `json:"url"`
	MaxAttempts int     `json:"maxAttempts"`
	// Data is the queued payload's plain values, so a failed item can be
	// queued again exactly as it was (the items command).
	Data map[string]any `json:"data"`
}

type ItemStarted struct {
	Base
	ID      string `json:"id"`
	Worker  int    `json:"worker"`
	Attempt int    `json:"attempt"`
}

type ItemFinished struct {
	Base
	ID      string `json:"id"`
	Attempt int    `json:"attempt"`
	// Outcome is ok, or partial when the handler logged warnings.
	Outcome  string   `json:"outcome"`
	Ms       int64    `json:"ms"`
	Warnings []string `json:"warnings"`
	// Label is a better label learned while scraping, e.g. the anime's title.
	Label string `json:"label,omitempty"`
}

type ItemFailed struct {
	Base
	ID         string       `json:"id"`
	Attempt    int          `json:"attempt"`
	WillRetry  bool         `json:"willRetry"`
	Error      string       `json:"error"`
	ErrorClass FailureClass `json:"errorClass"`
	Ms         int64        `json:"ms"`
}

// RunExpected is how many items the run expects in all, when its source can
// say (an AniList sync reads its queries' totals). Sent when the estimate
// changes; the newest one stands. More is true while the estimate can still
// grow (windows of a full walk not reached yet, or a window being walked
// again in parts): Expected is then a floor. Added in v1 as a new event
// type: a reader that does not know it drops it and loses nothing else.
type RunExpected struct {
	Base
	Expected int  `json:"expected"`
	More     bool `json:"more"`
}

type RunSummary struct {
	Base
	Known   int `json:"known"`
	OK      int `json:"ok"`
	Partial int `json:"partial"`
	Failed  int `json:"failed"`
	// Deduped is voice actors not queued again because the run had them.
	Deduped    int   `json:"deduped"`
	DurationMs int64 `json:"durationMs"`
}

// Sink is where events go. Publish must never block a scrape or panic.
type Sink interface {
	Publish(event Event)
	// Flush returns once everything published so far is sent or given up on,
	// and closes the sink.
	Flush()
}
