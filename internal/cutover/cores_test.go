package cutover

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func core(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

func TestOnlyCoresThatAnswerAreListed(t *testing.T) {
	works, broken, gone := core(t, 200), core(t, 503), "127.0.0.1:1"
	file := filepath.Join(t.TempDir(), "cores.yaml")
	if err := listCores(file, healthy(t.Context(), []string{gone, works, broken})); err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(list), "url:") != 1 || !strings.Contains(string(list), "url: http://"+works+"\n") {
		t.Errorf("want only %s in\n%s", works, list)
	}
	before, _ := os.Stat(file)
	if err := listCores(file, []string{works}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(file); !os.SameFile(before, after) {
		t.Error("the gateway has to read the same list again")
	}
	if err := listCores(file, healthy(t.Context(), []string{gone, broken})); err == nil {
		t.Error("nobody hears that no core answers")
	}
	if after, _ := os.Stat(file); !os.SameFile(before, after) {
		t.Error("the last list is gone")
	}
}

// When no core runs, Docker does not know the name and asks the DNS of the computer. Some networks answer
// every name, with an address of their own. Learners would send their passwords there.
func TestAnAddressOutsideOfTheNetworkIsNoCore(t *testing.T) {
	original := net.DefaultResolver
	defer func() { net.DefaultResolver = original }()
	for _, test := range []struct {
		address net.IP
		want    []string
	}{
		{net.IPv4(127, 1, 2, 3), []string{"shop-core-1:8080"}}, // this test runs in the network of 127.0.0.1
		{net.IPv4(192, 0, 2, 1), nil},
	} {
		net.DefaultResolver = answersEverything(t, test.address, "shop-core-1", "front")
		if cores, err := runningCores(t.Context()); err != nil || !slices.Equal(cores, test.want) {
			t.Errorf("%s: got %v and %v, want %v", test.address, cores, err, test.want)
		}
	}
}

// answersEverything is a DNS server that knows one address and one name.
func answersEverything(t *testing.T, address net.IP, name ...string) *net.Resolver {
	t.Helper()
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	go func() {
		question := make([]byte, 512)
		for {
			length, from, err := server.ReadFrom(question)
			if err != nil {
				return
			}
			end := 12 // of the header
			for question[end] != 0 {
				end += 1 + int(question[end])
			}
			kind := question[end+2] // 1 asks for an IPv4 address, 12 for a name
			found := []byte(address.To4())
			if kind == 12 {
				found = nil
				for _, part := range name {
					found = append(append(found, byte(len(part))), part...)
				}
				found = append(found, 0)
			}
			answer := slices.Clone(question[:min(length, end+5)])
			copy(answer[2:12], []byte{0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0})
			if kind == 1 || kind == 12 {
				answer[7] = 1
				answer = append(answer, 0xc0, 12, 0, kind, 0, 1, 0, 0, 0, 0, 0, byte(len(found)))
				answer = append(answer, found...)
			}
			_, _ = server.WriteTo(answer, from)
		}
	}()
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", server.LocalAddr().String())
	}}
}
