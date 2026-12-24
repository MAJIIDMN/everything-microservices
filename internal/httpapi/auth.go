package httpapi

import (
	"net"
	"net/http"
	"strings"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// SignedInFunc is a handler that needs to know who is calling.
type SignedInFunc func(w http.ResponseWriter, r *http.Request, caller auth.Identity) error

// Callers finds out who is calling.
type Callers struct {
	Tokens auth.Tokens
}

// SignedIn refuses guests before anything else happens.
func (c Callers) SignedIn(next SignedInFunc) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		caller, ok := c.Caller(r)
		if !ok {
			return problem.New(problem.Unauthenticated)
		}
		return next(w, r, caller)
	}
}

// Instructor also refuses learners.
func (c Callers) Instructor(next SignedInFunc) HandlerFunc {
	return c.SignedIn(func(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
		if caller.Role != "instructor" {
			return problem.New(problem.Forbidden)
		}
		return next(w, r, caller)
	})
}

// Caller reads the access token of a request. It returns false for a guest.
func (c Callers) Caller(r *http.Request) (auth.Identity, bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "bearer") {
		return auth.Identity{}, false
	}
	return c.Tokens.Read(token)
}

// ClientAddress is the address of the connection. shortcut: behind a proxy all clients share its
// address, read a header of the proxy once there is one.
func ClientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
