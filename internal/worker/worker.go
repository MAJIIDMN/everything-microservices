// Package worker repeats background jobs. Every process of the application runs them, so a job
// has to be safe next to itself.
package worker

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

type Job struct {
	Name  string
	Pause time.Duration   // between two rounds
	Wake  <-chan struct{} // ends a pause early. nil never does
	Run   func(ctx context.Context) error
}

type Worker struct {
	stop    chan struct{}
	cancel  context.CancelFunc
	running sync.WaitGroup
}

// Start gives each job a goroutine, so that one that waits does not hold up the others.
func Start(log *slog.Logger, jobs ...Job) *Worker {
	ctx, cancel := context.WithCancel(context.Background())
	w := &Worker{stop: make(chan struct{}), cancel: cancel}
	for _, job := range jobs {
		w.running.Go(func() {
			for {
				// The next round tries again. A dead worker would leave money unsettled.
				if err := round(ctx, job); err != nil {
					log.Error("job failed", "job", job.Name, logging.Error(err))
				}
				select {
				case <-w.stop: // before the next select, which picks at random when a call waits as well
					return
				default:
				}
				select {
				case <-w.stop:
					return
				case <-job.Wake:
				case <-time.After(job.Pause):
				}
			}
		})
	}
	return w
}

func round(ctx context.Context, job Job) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("panic: %v\n%s", cause, debug.Stack())
		}
	}()
	return job.Run(ctx)
}

// Stop lets the current rounds finish. When ctx ends first, it cancels them and returns the
// error of ctx.
func (w *Worker) Stop(ctx context.Context) error {
	close(w.stop)
	finished := make(chan struct{})
	go func() {
		w.running.Wait()
		close(finished)
	}()
	defer w.cancel()
	select {
	case <-finished:
		return nil
	case <-ctx.Done():
		w.cancel()
		<-finished
		return ctx.Err()
	}
}
