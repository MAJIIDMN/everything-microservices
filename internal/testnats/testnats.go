// Package testnats gives tests a place of their own at a NATS server, and ways to break it.
package testnats

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
)

// Variable names the NATS server for the tests. Without it they are skipped.
const Variable = "MARKET_TEST_NATS_URL"

var names atomic.Int64

// URL returns the address of the shared server, or skips the test.
func URL(t *testing.T) string {
	t.Helper()
	address := os.Getenv(Variable)
	if address == "" {
		t.Skip("needs NATS, see `make test-pg`")
	}
	return address
}

// Name returns a name for streams that no other test uses. They are deleted after the test.
func Name(t *testing.T, address string) string {
	t.Helper()
	name := fmt.Sprintf("test-%d-%d", os.Getpid(), names.Add(1))
	t.Cleanup(func() {
		conn, err := nats.Connect(address, nats.Timeout(5*time.Second))
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		js, err := jetstream.New(conn)
		if err != nil {
			t.Error(err)
			return
		}
		for _, stream := range []string{name, name + "-dead"} {
			if err := js.DeleteStream(context.Background(), stream); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
				t.Error(err)
			}
		}
	})
	return name
}

// Deliver does in one go what the relays and listeners do in the background: it sends what is due
// in the outboxes of from, and lets to handle events until the broker has none left.
func Deliver(ctx context.Context, from, to []*messaging.Module) (sent int, err error) {
	for _, module := range from {
		for {
			found, err := module.Send(ctx)
			if err != nil {
				return sent, fmt.Errorf("send events of %s: %w", module.Name, err)
			}
			if !found {
				break
			}
			sent++
		}
	}
	for started := time.Now(); time.Since(started) < 20*time.Second; {
		idle, err := to[0].Idle(ctx)
		if err != nil || idle {
			return sent, err
		}
		busy := false
		for _, module := range to {
			found, err := module.Listen(ctx, 0)
			if err != nil {
				return sent, fmt.Errorf("listen for %s: %w", module.Name, err)
			}
			busy = busy || found
		}
		if !busy { // somebody else has the event, or it waits for its next attempt
			time.Sleep(time.Millisecond)
		}
	}
	return sent, errors.New("the events do not come to rest")
}

// Proxy stands between a test and the server, and can cut the line.
type Proxy struct {
	URL string // with the credentials of the server

	target string
	mu     sync.Mutex
	cut    bool
	deaf   bool // the next answer gets lost, and the line with it
	open   map[net.Conn]bool
}

// NewProxy listens until the test ends.
func NewProxy(t *testing.T, address string) *Proxy {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &Proxy{target: parsed.Host, open: map[net.Conn]bool{}}
	parsed.Host = listener.Addr().String()
	p.URL = parsed.String()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go p.connect(client)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		p.Cut()
	})
	return p
}

func (p *Proxy) connect(client net.Conn) {
	server, err := net.Dial("tcp", p.target)
	if err != nil {
		_ = client.Close()
		return
	}
	p.mu.Lock()
	if p.cut {
		_, _ = client.Close(), server.Close()
	} else {
		p.open[client], p.open[server] = true, true
	}
	p.mu.Unlock()
	go p.copy(server, client, false) // the questions
	go p.copy(client, server, true)
}

func (p *Proxy) copy(to, from net.Conn, answers bool) {
	buffer := make([]byte, 32<<10)
	for {
		n, err := from.Read(buffer)
		p.mu.Lock()
		lost := answers && p.deaf
		p.cut = p.cut || lost
		p.mu.Unlock()
		if err != nil || lost {
			break
		}
		if _, err := to.Write(buffer[:n]); err != nil {
			break
		}
	}
	_, _ = to.Close(), from.Close()
	p.mu.Lock()
	delete(p.open, from)
	p.mu.Unlock()
}

// LoseAnswer lets the server hear what it is asked next, and cuts the line before its answer.
func (p *Proxy) LoseAnswer() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deaf = true
}

// Cut ends all connections and refuses new ones. What is on its way gets lost.
func (p *Proxy) Cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cut = true
	for conn := range p.open {
		_ = conn.Close()
	}
}

func (p *Proxy) Restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cut, p.deaf = false, false
}

// Container is a server that a test may kill.
type Container struct {
	URL  string
	t    *testing.T
	name string
}

// NewContainer starts a server from the image in the variable MARKET_TEST_NATS_IMAGE.
func NewContainer(t *testing.T) *Container {
	t.Helper()
	image := os.Getenv("MARKET_TEST_NATS_IMAGE")
	if image == "" {
		t.Skip("needs Docker, see `make test-pg`")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	c := &Container{URL: "nats://" + address, t: t, name: fmt.Sprintf("everything-ms-nats-%d", os.Getpid())}
	c.docker("run", "--detach", "--name", c.name, "--memory", "128m", "--cpus", "1", "--publish", address+":4222", image, "-js", "-sd", "/tmp/data")
	t.Cleanup(func() { c.docker("rm", "--force", c.name) })
	return c
}

// Kill gives the server no chance to write anything down.
func (c *Container) Kill()  { c.docker("kill", c.name) }
func (c *Container) Start() { c.docker("start", c.name) }

func (c *Container) docker(args ...string) {
	c.t.Helper()
	if output, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		c.t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}
