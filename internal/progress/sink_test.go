package progress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePublisher struct {
	mu     sync.Mutex
	ids    []string
	fail   bool
	closed bool
}

func (f *fakePublisher) Publish(_ context.Context, subject string, payload []byte, msgID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("no responders")
	}
	var ev map[string]any
	if err := json.Unmarshal(payload, &ev); err != nil {
		return err
	}
	f.ids = append(f.ids, msgID)
	return nil
}

func (f *fakePublisher) Close() { f.closed = true }

func TestJetStreamSinkSendsInOrderWithMsgIDs(t *testing.T) {
	pub := &fakePublisher{}
	sink := NewJetStreamSink(pub, "scrape.runs.r.items", func(string, string) {}, 100, 1)
	tr := NewTracker("r", sink, 4, nil, fixedClock())
	tr.RunStarted("x", 1)
	for i := 0; i < 5; i++ {
		tr.Enqueue(context.Background(), URLData("https://myanimelist.net/anime/1/x"))
	}
	sink.Flush()
	require.Len(t, pub.ids, 6)
	base := seqBase(fixedClock()())
	assert.Equal(t, fmt.Sprintf("r-%d", base+1), pub.ids[0])
	assert.Equal(t, fmt.Sprintf("r-%d", base+6), pub.ids[5])
	assert.True(t, pub.closed)
}

func TestJetStreamSinkNeverBlocksOnFailures(t *testing.T) {
	var warnings []string
	pub := &fakePublisher{fail: true}
	sink := NewJetStreamSink(pub, "s", func(_, m string) { warnings = append(warnings, m) }, 100, 4)
	tr := NewTracker("r", sink, 4, nil, fixedClock())
	tr.RunStarted("x", 1)
	tr.RunSummary()
	sink.Flush()
	assert.Equal(t, 2, sink.Failed())
	require.NotEmpty(t, warnings)
	assert.Contains(t, warnings[0], "could not publish progress events")
}

func TestRunSubjectIsSubjectSafe(t *testing.T) {
	assert.Equal(t, "scrape.runs.scrape-manga-1_2.items", RunSubject("scrape.runs", "scrape-manga-1.2"))
}
