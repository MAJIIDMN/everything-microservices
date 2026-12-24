// Package serve runs a program that answers requests and does background work, and stops it in
// order. All programs of the shop share it.
package serve

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// How long a stop waits for work that has begun.
const shutdownTimeout = 20 * time.Second

// Run serves until ctx ends, then finishes the open requests and the rounds of the jobs.
func Run(ctx context.Context, log *slog.Logger, address string, handler http.Handler, jobs ...worker.Job) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       time.Minute,
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	log.Info("listening", "address", listener.Addr().String())

	background := worker.Start(log, jobs...)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	select {
	case err = <-served: // the server failed, nobody asked it to stop
	case <-ctx.Done():
	}

	log.Info("stopping")
	grace, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	rounds := make(chan error, 1)
	go func() { rounds <- background.Stop(grace) }()
	err = errors.Join(err, server.Shutdown(grace), <-rounds)
	log.Info("stopped")
	return err
}
