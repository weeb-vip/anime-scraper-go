package progress

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// LogFunc is where the tracker's own lines go: level, message, and the item
// the line is about.
type LogFunc func(level, message, itemID string)

// QueuedItem is what actually goes into the crawler's queue: the caller's
// data plus the item it is.
type QueuedItem struct {
	ID    string
	Kind  Kind
	Label string
	URL   string
	Data  Data
}

func (q *QueuedItem) String() string { return DescribeItem(q.Kind, q.Label, q.URL) }

type itemState string

const (
	stateQueued   itemState = "queued"
	stateRunning  itemState = "running"
	stateOK       itemState = "ok"
	statePartial  itemState = "partial"
	stateFailed   itemState = "failed"
	stateRetrying itemState = "retrying"
)

type trackedItem struct {
	id            string
	kind          Kind
	label         string
	url           string
	attempt       int
	startedAt     time.Time
	closedAttempt int
	state         itemState
}

// dedupedKinds are queued once per run however many pages link to them.
var dedupedKinds = map[Kind]bool{KindPerson: true}

// Tracker gives every queued item an id, a kind, a parent and a label, and
// reports what happens to it. The crawler calls Enqueue from Queue, Start and
// Finish around every task, and Fail on every failed attempt; nothing in the
// scrape handlers has to know about it.
type Tracker struct {
	run         string
	sink        Sink
	maxAttempts int
	log         LogFunc
	now         func() time.Time

	mu sync.Mutex
	// seq is the last seq sent; it starts at seqBase.
	seq       int64
	items     map[string]*trackedItem
	seenURLs  map[Kind]map[string]bool
	deduped   int
	startedAt time.Time
	// expected and expectedMore are the last run.expected sent; expectedSet
	// whether one was.
	expected     int
	expectedMore bool
	expectedSet  bool
}

func NewTracker(run string, sink Sink, maxAttempts int, log LogFunc, now func() time.Time) *Tracker {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = func(string, string, string) {}
	}
	return &Tracker{
		run:         run,
		sink:        sink,
		maxAttempts: maxAttempts,
		log:         log,
		now:         now,
		items:       map[string]*trackedItem{},
		seenURLs:    map[Kind]map[string]bool{},
		startedAt:   now(),
		seq:         seqBase(now()),
	}
}

// seqBase is where a tracker's seq starts: the clock, in microseconds.
//
// A run can be several processes under one SCRAPE_RUN -- the AniList CronJob
// runs `sync anilist --kind anime; sync anilist --kind manga` in one pod --
// and seq must keep increasing across them: scraper-api orders a run's events
// by it, streams what changed after a seq, and JetStream de-duplicates on
// Nats-Msg-Id <run>-<seq> for two minutes, so a second process starting again
// at 1 would have its first events dropped as repeats of the first's.
//
// Seeded from the clock, a later process starts above an earlier one's last
// seq as long as the earlier one sent fewer events than the microseconds it
// ran -- under a million a second, where a run sends thousands at most -- and
// the clock did not step back between them. Unix microseconds (about 1.8e15)
// stay below 2^53, so a seq survives JSON in a browser.
func seqBase(t time.Time) int64 {
	return t.UnixMicro()
}

func (t *Tracker) Run() string { return t.run }

// DedupedCount is the voice actors not queued again in this run.
func (t *Tracker) DedupedCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.deduped
}

// emit stamps and publishes an event. Callers hold t.mu, which is what keeps
// seq in emit order.
func (t *Tracker) emit(ev string, event Event) {
	t.seq++
	b := event.base()
	b.V = EventVersion
	b.Ev = ev
	b.Run = t.run
	b.Seq = t.seq
	b.Ts = t.now().UnixMilli()
	t.sink.Publish(event)
}

func (t *Tracker) RunStarted(command string, workers int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.emit("run.started", &RunStarted{Command: command, Workers: workers})
}

// Expect reports how many items the run expects in all (run.expected), and
// whether that can still grow. Only a change is sent.
func (t *Tracker) Expect(n int, more bool) {
	if n < 0 {
		n = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.expectedSet && t.expected == n && t.expectedMore == more {
		return
	}
	t.expected, t.expectedMore, t.expectedSet = n, more, true
	t.emit("run.expected", &RunExpected{Expected: n, More: more})
}

func (t *Tracker) nextID(kind Kind, d Data, u string) string {
	var base string
	malID := MalIDFromURL(u)
	switch {
	case syncKinds[kind] && d.IDString() != "":
		base = string(kind) + ":" + d.IDString()
	case kind == KindSeason:
		if sy := d.String("seasonYear"); sy != "" {
			base = "season:" + strings.ToLower(sy)
		} else {
			base = fmt.Sprintf("season:%d", len(t.items)+1)
		}
	case malID != "":
		base = string(kind) + ":" + malID
	default:
		base = fmt.Sprintf("%s:%d", kind, len(t.items)+1)
	}
	id := base
	for n := 2; t.items[id] != nil; n++ {
		id = fmt.Sprintf("%s~%d", base, n)
	}
	return id
}

// Enqueue registers data about to be queued from ctx (whose scope, if any, is
// the parent). It returns what to queue, or nil when the run already has this
// item and it should not be queued again.
func (t *Tracker) Enqueue(ctx context.Context, d Data) *QueuedItem {
	u := d.URL()
	kind := ClassifyItem(d)

	t.mu.Lock()
	defer t.mu.Unlock()

	if dedupedKinds[kind] && u != "" {
		seen := t.seenURLs[kind]
		if seen == nil {
			seen = map[string]bool{}
			t.seenURLs[kind] = seen
		}
		key := strings.TrimRight(u, "/")
		if seen[key] {
			t.deduped++
			return nil
		}
		seen[key] = true
	}

	var parent *trackedItem
	parentLabel := ""
	if scope := ScopeFrom(ctx); scope != nil {
		parent = t.items[scope.ID]
		if parent != nil {
			parentLabel = parent.label
			if l := scope.Label(); l != "" {
				parentLabel = l
			}
		}
	}
	label := LabelFor(kind, d, parentLabel)
	id := t.nextID(kind, d, u)

	t.items[id] = &trackedItem{id: id, kind: kind, label: label, url: u, state: stateQueued}
	var parentID *string
	if parent != nil {
		p := parent.id
		parentID = &p
	}
	t.emit("item.queued", &ItemQueued{
		ID:          id,
		Kind:        kind,
		Parent:      parentID,
		Label:       label,
		URL:         u,
		MaxAttempts: t.maxAttempts,
		Data:        PlainData(d),
	})
	return &QueuedItem{ID: id, Kind: kind, Label: label, URL: u, Data: d}
}

// Start reports an attempt starting on a worker and returns the context the
// handler runs in, carrying the item's scope.
func (t *Tracker) Start(ctx context.Context, q *QueuedItem, worker int) (context.Context, *ItemScope) {
	t.mu.Lock()
	item := t.items[q.ID]
	if item == nil {
		t.mu.Unlock()
		return ctx, nil
	}
	item.attempt++
	item.startedAt = t.now()
	item.state = stateRunning
	attempt := item.attempt
	t.emit("item.started", &ItemStarted{ID: item.id, Worker: worker, Attempt: attempt})
	what := DescribeItem(item.kind, item.label, item.url)
	t.mu.Unlock()

	t.log("debug", fmt.Sprintf("started %s, attempt %d of %d, worker %d", what, attempt, t.maxAttempts, worker), item.id)
	scope := &ItemScope{ID: item.id, Attempt: attempt}
	return WithScope(ctx, scope), scope
}

// Finish reports a handler that returned without error.
//
// The crawler may already have given up on this attempt -- its task timeout
// does not stop a handler that ignores its context, only stops waiting for it
// -- in which case Fail has reported it and this late finish is noise.
func (t *Tracker) Finish(q *QueuedItem, scope *ItemScope) {
	if scope == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	item := t.items[q.ID]
	if item == nil || item.attempt != scope.Attempt || item.closedAttempt >= scope.Attempt {
		return
	}
	item.closedAttempt = scope.Attempt
	warnings := scope.Warnings()
	if len(warnings) > 0 {
		item.state = statePartial
	} else {
		item.state = stateOK
	}
	label := scope.Label()
	if label != "" {
		item.label = label
	}
	if warnings == nil {
		warnings = []string{}
	}
	t.emit("item.finished", &ItemFinished{
		ID:       item.id,
		Attempt:  scope.Attempt,
		Outcome:  string(item.state),
		Ms:       t.now().Sub(item.startedAt).Milliseconds(),
		Warnings: warnings,
		Label:    label,
	})
}

// Fail reports a failed attempt, which may be retried.
func (t *Tracker) Fail(q *QueuedItem, err error, willRetry bool) {
	t.fail(q, err, willRetry, true)
}

// Drop fails an item that will not run because the run stopped, without a log
// line each: a stopped run can drop tens of thousands of queued pages.
func (t *Tracker) Drop(q *QueuedItem, err error) {
	t.fail(q, err, false, false)
}

func (t *Tracker) fail(q *QueuedItem, err error, willRetry, logIt bool) {
	message := "unknown error"
	if err != nil {
		message = err.Error()
	}
	t.mu.Lock()
	item := t.items[q.ID]
	if item == nil {
		t.mu.Unlock()
		return
	}
	// A task that times out before its handler even started still counts.
	attempt := item.attempt
	if attempt < 1 {
		attempt = 1
	}
	item.closedAttempt = attempt
	if willRetry {
		item.state = stateRetrying
	} else {
		item.state = stateFailed
	}
	var ms int64
	if !item.startedAt.IsZero() {
		ms = t.now().Sub(item.startedAt).Milliseconds()
	}
	t.emit("item.failed", &ItemFailed{
		ID:         item.id,
		Attempt:    attempt,
		WillRetry:  willRetry,
		Error:      message,
		ErrorClass: ClassifyError(message),
		Ms:         ms,
	})
	what := DescribeItem(item.kind, item.label, item.url)
	t.mu.Unlock()

	if !logIt {
		return
	}
	if willRetry {
		t.log("warn", fmt.Sprintf("Attempt %d of %d failed for %s: %s. It goes to the back of the queue.", attempt, t.maxAttempts, what, message), item.id)
		return
	}
	plural := "s"
	if attempt == 1 {
		plural = ""
	}
	t.log("error", fmt.Sprintf("Failed %s after %d attempt%s: %s", what, attempt, plural, message), item.id)
}

// Counts is the run's tally so far.
type Counts struct {
	Known, OK, Partial, Failed int
}

func (t *Tracker) Counts() Counts {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.countsLocked()
}

func (t *Tracker) countsLocked() Counts {
	c := Counts{Known: len(t.items)}
	for _, item := range t.items {
		switch item.state {
		case stateOK:
			c.OK++
		case statePartial:
			c.Partial++
		case stateFailed:
			c.Failed++
		}
	}
	return c
}

// RunSummary is the last event of a run.
func (t *Tracker) RunSummary() {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := t.countsLocked()
	t.emit("run.summary", &RunSummary{
		Known:      c.Known,
		OK:         c.OK,
		Partial:    c.Partial,
		Failed:     c.Failed,
		Deduped:    t.deduped,
		DurationMs: t.now().Sub(t.startedAt).Milliseconds(),
	})
}
