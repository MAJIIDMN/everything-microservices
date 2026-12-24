package httpapi

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// middleware gives every request an id, a time limit and a log line. It also answers for a
// handler that panicked and for a path that has no handler.
func (s *Server) middleware(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		started := time.Now()
		id := uuid.Must(uuid.NewV7()).String()
		handler, pattern := mux.Handler(r)
		ctx, seen := observe(r, pattern)
		ctx, cancel := context.WithTimeout(logging.WithRequestID(ctx, id), s.timeout())
		defer cancel()
		r = r.WithContext(ctx)
		s.findClient(r)
		w := &statusWriter{ResponseWriter: rw}
		w.Header().Set("X-Request-Id", id)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store") // tokens, names and orders

		defer func() {
			if cause := recover(); cause != nil {
				s.Log.ErrorContext(ctx, "panic", "cause", cause, "stack", string(debug.Stack()))
				if w.status == 0 {
					writeProblem(w, r, problem.New(problem.Internal))
				}
			}
			s.Log.InfoContext(ctx, "request",
				"method", r.Method, "route", r.Pattern, "status", w.status,
				slog.Float64("duration_ms", float64(time.Since(started).Microseconds())/1000))
			seen(w.status, time.Since(started))
		}()

		if pattern == "" {
			writeUnrouted(w, r, handler)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// findClient puts the address of the client in the place of the gateway's. Everybody can send the
// header, so it only counts on a connection from the gateway. The gateway writes the address that it
// sees behind what a client has sent, so only the last one is true.
func (s *Server) findClient(r *http.Request) {
	if s.Gateway == "" || ClientAddress(r) != s.Gateway {
		return
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	if client, err := netip.ParseAddr(strings.TrimSpace(hops[len(hops)-1])); err == nil {
		r.RemoteAddr = net.JoinHostPort(client.String(), "0")
	}
}

func (s *Server) timeout() time.Duration {
	if s.Timeout == 0 {
		return defaultTimeout
	}
	return s.Timeout
}

// AfterUpload starts the time limit again. A large body may take longer than the first one, up to
// the ReadTimeout of the server.
func AfterUpload(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), defaultTimeout)
}

// writeUnrouted turns the plain text answers of the mux, 404 and 405, into problem documents.
func writeUnrouted(w http.ResponseWriter, r *http.Request, handler http.Handler) {
	muxAnswer := &discardWriter{header: http.Header{}}
	handler.ServeHTTP(muxAnswer, r)
	if muxAnswer.status != http.StatusMethodNotAllowed {
		writeProblem(w, r, problem.New(problem.NotFound))
		return
	}
	w.Header().Set("Allow", muxAnswer.header.Get("Allow"))
	writeProblem(w, r, problem.New(problem.MethodNotAllowed))
}

// statusWriter remembers the status for the log.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

// Unwrap lets the standard library reach the original writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// discardWriter keeps the status and the headers and throws the body away.
type discardWriter struct {
	header http.Header
	status int
}

func (w *discardWriter) Header() http.Header            { return w.header }
func (w *discardWriter) WriteHeader(status int)         { w.status = status }
func (w *discardWriter) Write(body []byte) (int, error) { return len(body), nil }
