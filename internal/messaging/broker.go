package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

// Broker is the connection to NATS JetStream. It holds two streams: the events that somebody
// still has to handle, and the dead letters, which are events that a listener failed on too often.
type Broker struct {
	conn *nats.Conn
	js   jetstream.JetStream
	name string // of the stream, and the first part of each subject
}

// Limits of the streams. A full stream refuses new events, so they wait in the outboxes. The
// other choice, to drop the oldest event, would lose money.
const (
	maxEventBytes = 256 << 20
	maxDeadBytes  = 64 << 20
	// The broker forgets an event that arrives twice within this time. The inboxes catch the rest.
	duplicateWindow = 10 * time.Minute
)

// ErrNoBroker means that there is no connection right now. It comes back by itself.
var ErrNoBroker = errors.New("the broker is not connected")

// Connect returns at once, also when the broker is away. The connection is made, and made again
// after each loss, in the background.
func Connect(url, name string, log *slog.Logger) (*Broker, error) {
	conn, err := nats.Connect(url,
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(250*time.Millisecond),
		// Without this, a send during an outage would wait in memory and look like a slow one. The
		// outbox is the place where events wait.
		nats.ReconnectBufSize(-1),
		nats.Timeout(2*time.Second),
		nats.PingInterval(5*time.Second), // finds a broker that hangs
		nats.ConnectHandler(func(*nats.Conn) { log.Info("broker connected") }),
		nats.ReconnectHandler(func(*nats.Conn) { log.Info("broker connected again") }),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil { // nil after Close
				log.Warn("broker lost", logging.Error(err))
			}
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			log.Warn("broker reports", logging.Error(err))
		}),
	)
	if err != nil {
		return nil, err
	}
	js, err := jetstream.New(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &Broker{conn: conn, js: js, name: name}, nil
}

func (b *Broker) Close() { b.conn.Close() }

// Ready returns an error when the broker does not answer.
func (b *Broker) Ready(ctx context.Context) error {
	if !b.conn.IsConnected() {
		return ErrNoBroker
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return b.conn.FlushWithContext(ctx)
}

// Ready returns an error when the broker does not answer.
func (b *Bus) Ready(ctx context.Context) error { return b.broker.Ready(ctx) }

func (b *Broker) deadName() string { return b.name + "-dead" }

// subject is where an event travels, for example "market.payments.PaymentCaptured.v1".
func (b *Broker) subject(source, eventType string, version int) string {
	return fmt.Sprintf("%s.%s.%s.v%d", b.name, source, eventType, version)
}

// topology is what one process has made at the broker: the streams, and a durable consumer for
// each of its modules that listen. The consumer remembers at the broker what its module has not
// handled yet, so the module may be away for a while.
type topology struct {
	mu        sync.Mutex
	consumers map[string]jetstream.Consumer // by module, nil until they exist
}

// consumers makes the streams and consumers, or returns those that it has made before.
//
// The stream keeps an event only as long as a consumer waits for it. So the consumers have to
// exist before the first event is sent, and every sender comes through here.
func (b *Bus) consumers(ctx context.Context) (map[string]jetstream.Consumer, error) {
	b.topology.mu.Lock()
	defer b.topology.mu.Unlock()
	if b.topology.consumers != nil {
		return b.topology.consumers, nil
	}
	if !b.broker.conn.IsConnected() {
		return nil, ErrNoBroker
	}
	stream, err := b.streams(ctx)
	if err != nil {
		return nil, err
	}
	name := b.broker.name
	subjects := map[string][]string{}
	for eventType, listeners := range b.subscribers {
		for _, listener := range listeners {
			if listener.module.AloneAtBroker {
				if here, err := listener.module.here(ctx); err != nil {
					return nil, err
				} else if !here {
					// One may be left from before the module was retired, and nobody would ever empty it.
					if err := b.broker.StopKeeping(ctx, listener.module.Consumer); err != nil {
						return nil, err
					}
					continue
				}
			}
			subjects[listener.module.Consumer] = append(subjects[listener.module.Consumer], name+".*."+eventType+".v1")
		}
	}
	consumers := map[string]jetstream.Consumer{}
	for module, filters := range subjects {
		consumers[module], err = stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
			Durable:        module,
			FilterSubjects: filters,
			AckPolicy:      jetstream.AckExplicitPolicy,
			AckWait:        b.AckWait,
			MaxDeliver:     -1, // the listener counts, see handle
			MaxAckPending:  1000,
		})
		if err != nil {
			return nil, fmt.Errorf("consumer %s: %w", module, err)
		}
	}
	b.topology.consumers = consumers
	return consumers, nil
}

// streams makes both streams and returns the one of the events.
func (b *Bus) streams(ctx context.Context) (jetstream.Stream, error) {
	name := b.broker.name
	if b.StreamsOfOthers {
		stream, err := b.broker.js.Stream(ctx, name)
		if errors.Is(err, jetstream.ErrStreamNotFound) {
			return nil, ErrNoBroker // nobody has made it yet, look again later
		}
		return stream, err
	}
	stream, err := b.broker.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       name,
		Subjects:   []string{name + ".>"},
		Retention:  jetstream.InterestPolicy,
		Discard:    jetstream.DiscardNew,
		MaxBytes:   maxEventBytes,
		Duplicates: duplicateWindow,
		Storage:    jetstream.FileStorage,
	})
	if err != nil {
		return nil, fmt.Errorf("stream %s: %w", name, err)
	}
	_, err = b.broker.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       b.broker.deadName(),
		Subjects:   []string{b.broker.deadName() + ".>"},
		Discard:    jetstream.DiscardNew,
		MaxBytes:   maxDeadBytes,
		Duplicates: duplicateWindow,
		Storage:    jetstream.FileStorage,
	})
	if err != nil {
		return nil, fmt.Errorf("stream %s: %w", b.broker.deadName(), err)
	}
	return stream, nil
}

// Subscribed returns nil once the consumers of this process exist. From then on the broker keeps
// every event for them, also while nobody listens.
func (b *Bus) Subscribed(ctx context.Context) error {
	_, err := b.consumers(ctx)
	return err
}

// StopKeeping makes the broker forget a consumer, and with it the events that wait for nobody else.
func (b *Broker) StopKeeping(ctx context.Context, consumer string) error {
	err := b.js.DeleteConsumer(ctx, b.name, consumer)
	if errors.Is(err, jetstream.ErrConsumerNotFound) || errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	return err
}

// forgetConsumers makes the next caller create everything again. Needed after the broker has lost
// its disk.
func (b *Bus) forgetConsumers() {
	b.topology.mu.Lock()
	defer b.topology.mu.Unlock()
	b.topology.consumers = nil
}

// send returns nil once the broker has stored the message.
func (b *Broker) send(ctx context.Context, subject, id string, header nats.Header, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := b.js.PublishMsg(ctx, &nats.Msg{Subject: subject, Header: header, Data: data}, jetstream.WithMsgID(id))
	return err
}

// DeadLetter is an event that one listener could not handle.
type DeadLetter struct {
	Sequence uint64 // in the stream of the dead letters
	Listener string // the module
	Reason   string
	Event    Event
	payload  []byte
}

const (
	headerListener = "Market-Listener"
	headerReason   = "Market-Reason"
)

// bury moves an event that a listener failed on to the dead letters. sequence is its number in
// the stream of the events. It makes a second call for the same event harmless.
func (b *Broker) bury(ctx context.Context, listener string, sequence uint64, payload []byte, cause error) error {
	header := nats.Header{}
	header.Set(headerListener, listener)
	// Only what a log may hold as well: no values from the database.
	header.Set(headerReason, strings.ReplaceAll(logging.Error(cause).Value.String(), "\n", " "))
	id := listener + "." + strconv.FormatUint(sequence, 10)
	return b.send(ctx, b.deadName()+"."+listener, id, header, payload)
}

// DeadLetters lists the events that wait for somebody to look at them.
func (b *Bus) DeadLetters(ctx context.Context) (letters []DeadLetter, err error) {
	defer func() {
		if err != nil && !b.broker.conn.IsConnected() {
			err = ErrNoBroker // the client has several errors for this
		}
	}()
	stream, err := b.deadStream(ctx)
	if err != nil {
		return nil, err
	}
	for next := uint64(1); ; {
		message, err := stream.GetMsg(ctx, next, jetstream.WithGetMsgSubject(b.broker.deadName()+".>"))
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			return letters, nil
		}
		if err != nil {
			return nil, err
		}
		letter := DeadLetter{
			Sequence: message.Sequence,
			Listener: message.Header.Get(headerListener),
			Reason:   message.Header.Get(headerReason),
			payload:  message.Data,
		}
		_ = json.Unmarshal(message.Data, &letter.Event) // a broken event is a dead letter without one
		letters = append(letters, letter)
		next = message.Sequence + 1
	}
}

// Replay sends a dead letter again as the event that it was, with five new attempts. All listeners
// get it, and those that have handled it ignore it. An event that is too old stays where it is.
func (b *Bus) Replay(ctx context.Context, letter DeadLetter) error {
	stream, err := b.deadStream(ctx)
	if err != nil {
		return err
	}
	event := letter.Event
	if event.ID == uuid.Nil {
		return errors.New("this is no event")
	}
	if b.tooOld(event) { // even those that have handled it would refuse it now
		return ErrTooOld
	}
	// Not the id of the event alone, or the broker might take it for the first copy.
	id := fmt.Sprintf("%s.replay.%d", event.ID, letter.Sequence)
	if err := b.broker.send(ctx, b.broker.subject(event.Source, event.Type, event.Version), id, nil, letter.payload); err != nil {
		return err
	}
	return stream.DeleteMsg(ctx, letter.Sequence)
}

func (b *Bus) deadStream(ctx context.Context) (jetstream.Stream, error) {
	if _, err := b.consumers(ctx); err != nil {
		return nil, err
	}
	return b.broker.js.Stream(ctx, b.broker.deadName())
}

// Idle tells whether every event that was sent has been handled or buried.
func (m *Module) Idle(ctx context.Context) (bool, error) {
	b := m.bus
	if _, err := b.consumers(ctx); err != nil {
		return false, err
	}
	stream, err := b.broker.js.Stream(ctx, b.broker.name)
	if err != nil {
		return false, err
	}
	return stream.CachedInfo().State.Msgs == 0, nil
}
