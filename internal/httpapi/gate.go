package httpapi

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
)

// Gate lets only as many requests through at once as it has places. The others wait, and answer 503
// when their time is over.
//
// It stands in front of what needs many MiB of memory for one request. Without it, a few clients
// could use up the memory of the process, and that ends it for everybody.
type Gate chan struct{}

func NewGate(places int) Gate { return make(Gate, places) }

// Let puts a handler behind the gate. Its place is free again when the answer is written.
func (g Gate) Let(next SignedInFunc) SignedInFunc {
	return func(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
		select {
		case g <- struct{}{}:
		case <-r.Context().Done():
			return r.Context().Err()
		}
		defer func() { <-g }()
		return next(w, r, caller)
	}
}
