package cutover

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

// WatchCores writes the cores that run and answer into a file of the gateway, until ctx ends. The
// gateway takes every server in its files for healthy at first, and again after each change of any
// file. So a core must not be in there before it works. See docs/adr/0020-gateway.md.
func WatchCores(ctx context.Context, log *slog.Logger, file string) {
	for {
		running, err := runningCores(ctx)
		if err == nil {
			err = listCores(file, healthy(ctx, running))
		}
		if err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "the list of the cores stays as it is", logging.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// runningCores asks the DNS of Docker. It knows the address of every core that runs, and the name of the
// container behind it. A name is better than an address, which another program may get one day.
func runningCores(ctx context.Context) ([]string, error) {
	addresses, err := net.DefaultResolver.LookupHost(ctx, "core")
	if err != nil {
		return nil, err
	}
	networks, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var cores []string
	for _, address := range addresses {
		// Without a core, Docker asks the DNS of the computer for the name. Whatever that finds is a stranger.
		isNeighbour := slices.ContainsFunc(networks, func(network net.Addr) bool {
			own, ok := network.(*net.IPNet)
			return ok && own.Contains(net.ParseIP(address))
		})
		if !isNeighbour {
			continue
		}
		names, err := net.DefaultResolver.LookupAddr(ctx, address)
		if err != nil {
			return nil, err
		}
		container, _, _ := strings.Cut(names[0], ".") // the rest is the name of the network
		cores = append(cores, container+":8080")
	}
	return cores, nil
}

// healthy returns the cores that answer, in a fixed order.
func healthy(ctx context.Context, cores []string) []string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var (
		checks sync.WaitGroup
		mu     sync.Mutex
		passed []string
	)
	for _, core := range cores {
		checks.Go(func() {
			request, err := http.NewRequestWithContext(ctx, "GET", "http://"+core+"/healthz", nil)
			if err != nil {
				return
			}
			answer, err := http.DefaultClient.Do(request)
			if err != nil {
				return
			}
			_ = answer.Body.Close()
			if answer.StatusCode == http.StatusOK {
				mu.Lock()
				defer mu.Unlock()
				passed = append(passed, core)
			}
		})
	}
	checks.Wait()
	slices.Sort(passed)
	return passed
}

// listCores changes the file only when the cores have changed, because the gateway reads it each time.
func listCores(file string, cores []string) error {
	if len(cores) == 0 {
		// An empty list would help nobody, and the only core is found sooner after a restart when it is still there.
		return errors.New("no core answers")
	}
	var list strings.Builder
	list.WriteString("# `market watch-cores` writes this file. It holds the cores that run and answer.\n" +
		"http:\n  services:\n    core:\n      loadBalancer:\n        serversTransport: neighbours\n        servers:\n")
	for _, core := range cores {
		fmt.Fprintf(&list, "          - url: http://%s\n", core)
	}
	if old, err := os.ReadFile(file); err == nil && string(old) == list.String() {
		return nil
	}
	return writeRoute(file, []byte(list.String()))
}
