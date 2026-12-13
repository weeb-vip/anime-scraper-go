package progress

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// SinkLog is where the sink's own warnings go.
type SinkLog func(level, message string)

var reSubjectUnsafe = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// RunSubject is the subject a run's item events go to.
func RunSubject(prefix, run string) string {
	return prefix + "." + reSubjectUnsafe.ReplaceAllString(run, "_") + ".items"
}

// NullSink drops events. Used when NATS is not configured.
type NullSink struct{}

func (NullSink) Publish(Event) {}
func (NullSink) Flush()        {}

// Publisher sends one message and waits for its ack.
type Publisher interface {
	Publish(ctx context.Context, subject string, payload []byte, msgID string) error
	Close()
}

const (
	// DefaultMaxBuffer caps unsent events (a few hundred bytes each).
	DefaultMaxBuffer = 1_000_000
	// DefaultMaxInFlight is how many publishes await their ack at once.
	DefaultMaxInFlight = 512
)

// JetStreamSink sends events in emit order without ever holding up a scrape.
//
// Publish only appends to a buffer; one goroutine drains it, keeping up to
// maxInFlight publishes awaiting their ack at once. Every publish goes out on
// one connection in emit order, and JetStream stores a connection's messages
// in arrival order, so the stream keeps the scraper's order without waiting a
// round trip per event. A failure is logged once and the event dropped:
// progress is a view of the run, never a reason to stop it. Each message
// carries Nats-Msg-Id = <run>-<seq>, so a resend is de-duplicated.
//
// Past maxBuffer unsent events, new item.queued events are dropped first;
// state changes still get in up to a further tenth, so a run's progress stays
// right even if its backlog is incomplete.
type JetStreamSink struct {
	publisher   Publisher
	subject     string
	log         SinkLog
	maxBuffer   int
	hardMax     int
	maxInFlight int

	mu          sync.Mutex
	cond        *sync.Cond
	buffer      []Event
	closed      bool
	failures    int
	drops       int
	warnedFail  bool
	warnedDrop  bool
	done        chan struct{}
}

func NewJetStreamSink(publisher Publisher, subject string, log SinkLog, maxBuffer, maxInFlight int) *JetStreamSink {
	if maxBuffer < 1 {
		maxBuffer = DefaultMaxBuffer
	}
	if maxInFlight < 1 {
		maxInFlight = DefaultMaxInFlight
	}
	s := &JetStreamSink{
		publisher:   publisher,
		subject:     subject,
		log:         log,
		maxBuffer:   maxBuffer,
		hardMax:     maxBuffer + (maxBuffer+9)/10,
		maxInFlight: maxInFlight,
		done:        make(chan struct{}),
	}
	s.cond = sync.NewCond(&s.mu)
	go s.drain()
	return s
}

func (s *JetStreamSink) Publish(event Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	limit := s.hardMax
	isQueued := event.base().Ev == "item.queued"
	if isQueued {
		limit = s.maxBuffer
	}
	if len(s.buffer) >= limit {
		s.drops++
		if !s.warnedDrop {
			s.warnedDrop = true
			what := "events"
			if isQueued {
				what = "item.queued events"
			}
			s.log("warn", fmt.Sprintf("progress events are backing up (%d unsent); dropping new %s", len(s.buffer), what))
		}
		return
	}
	s.buffer = append(s.buffer, event)
	s.cond.Signal()
}

func (s *JetStreamSink) drain() {
	defer close(s.done)
	slots := make(chan struct{}, s.maxInFlight)
	var wg sync.WaitGroup
	for {
		s.mu.Lock()
		for len(s.buffer) == 0 && !s.closed {
			s.cond.Wait()
		}
		if len(s.buffer) == 0 && s.closed {
			s.mu.Unlock()
			break
		}
		event := s.buffer[0]
		s.buffer[0] = nil
		s.buffer = s.buffer[1:]
		s.mu.Unlock()

		payload, err := json.Marshal(event)
		if err != nil {
			s.noteFailure(err)
			continue
		}
		b := event.base()
		msgID := fmt.Sprintf("%s-%d", b.Run, b.Seq)

		// Taking a slot before the goroutine starts keeps publishes leaving
		// in emit order on the one connection.
		slots <- struct{}{}
		wg.Add(1)
		ack := s.startPublish(payload, msgID)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := ack(); err != nil {
				s.noteFailure(err)
			}
		}()
	}
	wg.Wait()
}

// startPublish sends the message now and returns a function that waits for
// its ack.
func (s *JetStreamSink) startPublish(payload []byte, msgID string) func() error {
	if async, ok := s.publisher.(AsyncPublisher); ok {
		return async.PublishAsync(s.subject, payload, msgID)
	}
	return func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.publisher.Publish(ctx, s.subject, payload, msgID)
	}
}

func (s *JetStreamSink) noteFailure(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
	if !s.warnedFail {
		s.warnedFail = true
		s.log("warn", fmt.Sprintf("could not publish progress events to %s: %v. The scrape carries on; the admin panel will not see its items.", s.subject, err))
	}
}

// Failed is events not delivered: dropped at the cap or failed to publish.
func (s *JetStreamSink) Failed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failures + s.drops
}

// Dropped is events dropped because the buffer was full.
func (s *JetStreamSink) Dropped() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.drops
}

func (s *JetStreamSink) Flush() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.done
		return
	}
	s.closed = true
	s.cond.Broadcast()
	s.mu.Unlock()
	<-s.done

	s.mu.Lock()
	failed, drops, failures := s.failures+s.drops, s.drops, s.failures
	s.mu.Unlock()
	if failed > 0 {
		s.log("warn", fmt.Sprintf("%d progress events were not delivered (%d dropped at the buffer cap, %d failed to publish)", failed, drops, failures))
	}
	s.publisher.Close()
}

// AsyncPublisher can send without waiting for the ack, which is what lets
// publishes leave in order while their acks are awaited concurrently.
type AsyncPublisher interface {
	PublishAsync(subject string, payload []byte, msgID string) func() error
}

// NatsPublisher publishes to JetStream over a real connection.
type NatsPublisher struct {
	conn *nats.Conn
	js   jetstream.JetStream
}

func ConnectNats(url string) (*NatsPublisher, error) {
	servers := strings.Split(url, ",")
	for i := range servers {
		servers[i] = strings.TrimSpace(servers[i])
	}
	conn, err := nats.Connect(strings.Join(servers, ","),
		nats.Name("anime-scraper"),
		nats.Timeout(5*time.Second),
		nats.MaxReconnects(-1),
	)
	if err != nil {
		return nil, err
	}
	js, err := jetstream.New(conn, jetstream.WithPublishAsyncMaxPending(DefaultMaxInFlight))
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &NatsPublisher{conn: conn, js: js}, nil
}

func (p *NatsPublisher) Publish(ctx context.Context, subject string, payload []byte, msgID string) error {
	_, err := p.js.Publish(ctx, subject, payload, jetstream.WithMsgID(msgID))
	return err
}

func (p *NatsPublisher) PublishAsync(subject string, payload []byte, msgID string) func() error {
	future, err := p.js.PublishAsync(subject, payload, jetstream.WithMsgID(msgID))
	if err != nil {
		return func() error { return err }
	}
	return func() error {
		select {
		case <-future.Ok():
			return nil
		case err := <-future.Err():
			return err
		case <-time.After(5 * time.Second):
			return fmt.Errorf("publish ack timed out")
		}
	}
}

func (p *NatsPublisher) Close() {
	_ = p.conn.Drain()
}

// NewSink picks the sink from config. With no NATS URL or run name it logs
// one warning and returns a NullSink: the scraper runs as it always has.
func NewSink(natsURL, run, subjectPrefix string, log SinkLog) Sink {
	if natsURL == "" || run == "" {
		missing := "NATSURL"
		if natsURL != "" {
			missing = "SCRAPE_RUN"
		}
		log("warn", fmt.Sprintf("progress events off: %s is not set. The scrape runs as before; the admin panel shows its log only.", missing))
		return NullSink{}
	}
	if subjectPrefix == "" {
		subjectPrefix = "scrape.runs"
	}
	subject := RunSubject(subjectPrefix, run)
	publisher, err := ConnectNats(natsURL)
	if err != nil {
		log("warn", fmt.Sprintf("progress events off: could not connect to NATS at %s: %v. The scrape carries on.", natsURL, err))
		return NullSink{}
	}
	log("info", "progress events go to "+subject)
	return NewJetStreamSink(publisher, subject, log, DefaultMaxBuffer, DefaultMaxInFlight)
}
