package anilist

// expectation adds up the totals AniList gives each query of a walk
// (pageInfo.total, read on a query's first page) into how many titles the
// walk expects in all, and reports it through report (DiscoverQuery.Expect)
// whenever it changes.
//
// A total reads at most the result cap (AniList says 5000 for any bigger
// set), so a capped window's total is a floor until the smaller windows it is
// walked again as have all given theirs: while they come in it stands for
// at least its floor, then for their sum. pending is the walk's windows
// (or batches) whose total has not come in yet; while any are pending, or a
// split window is open, the count can still grow and is reported as a floor
// (more). Titles a split window's parts hand over twice are skipped by the
// walk, and its parts are disjoint, so the sum counts each title once.
type expectation struct {
	report func(n int, more bool)
	// settled is the totals of the windows walked or being walked whose
	// count is final.
	settled int
	// open is the split windows being walked, outermost first.
	open []split
	// pending is the windows not reached yet. guess is what they are
	// expected to add (from-catalog's MAL ids, one title each), 0 when
	// unknown, which leaves the count a floor.
	pending int
	guess   int
	// fixed: the count was made before the walk (count.go) and is final.
	fixed bool
	// sent is the last count reported, so a floor never goes down (a count
	// that failed part way starts again from nothing).
	sent int
}

// split is a window past the cap being walked as smaller ones: floor is its
// own (capped) total, sum the totals of its parts so far.
type split struct{ floor, sum int }

func (e *expectation) on() bool { return e != nil && e.report != nil && !e.fixed }

// restart forgets what was counted, keeping only what was sent.
func (e *expectation) restart() {
	*e = expectation{report: e.report, sent: e.sent}
}

// add counts a window's total once it is final.
func (e *expectation) add(n int) {
	if len(e.open) > 0 {
		e.open[len(e.open)-1].sum += n
	} else {
		e.settled += n
	}
}

// reached marks one pending window as reached: its total is about to come in.
// guess is what it was expected to add.
func (e *expectation) reached(guess int) {
	if !e.on() {
		return
	}
	e.pending = max(e.pending-1, 0)
	e.guess = max(e.guess-guess, 0)
}

// counted is a window's total, when the window is under the cap.
func (e *expectation) counted(n int) {
	if !e.on() {
		return
	}
	e.add(n)
	e.send()
}

// splitting is a capped window's total (its floor), as it is about to be
// walked again in parts; joined closes it once they are all walked.
func (e *expectation) splitting(floor int) {
	if !e.on() {
		return
	}
	e.open = append(e.open, split{floor: floor})
	e.send()
}

func (e *expectation) joined() {
	if !e.on() || len(e.open) == 0 {
		return
	}
	last := e.open[len(e.open)-1]
	e.open = e.open[:len(e.open)-1]
	// Its first floor titles were handed over before it split, whatever its
	// parts said (a part that failed gave no total).
	e.add(max(last.sum, last.floor))
	e.send()
}

// count is the titles expected so far, and whether that can still grow.
func (e *expectation) count() (int, bool) {
	inner := 0
	for i := len(e.open) - 1; i >= 0; i-- {
		inner = max(e.open[i].floor, e.open[i].sum+inner)
	}
	return e.settled + inner + e.guess, e.pending > 0 && e.guess == 0 || len(e.open) > 0
}

func (e *expectation) send() {
	n, more := e.count()
	if more {
		// A floor: what was sent before still stands.
		n = max(n, e.sent)
	}
	e.sent = n
	e.report(n, more)
}
