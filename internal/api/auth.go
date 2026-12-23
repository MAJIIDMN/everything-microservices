package api

import (
	"net"
	"net/http"
	"strings"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// signedInFunc is a handler that needs to know who is calling.
type signedInFunc func(w http.ResponseWriter, r *http.Request, caller auth.Identity) error

// signedIn refuses guests before anything else happens.
func (a *API) signedIn(next signedInFunc) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		caller, ok := a.caller(r)
		if !ok {
			return problem.New(problem.Unauthenticated)
		}
		return next(w, r, caller)
	}
}

// instructor also refuses learners.
func (a *API) instructor(next signedInFunc) handlerFunc {
	return a.signedIn(func(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
		if caller.Role != "instructor" {
			return problem.New(problem.Forbidden)
		}
		return next(w, r, caller)
	})
}

// caller reads the access token of a request. It returns false for a guest.
func (a *API) caller(r *http.Request) (auth.Identity, bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "bearer") {
		return auth.Identity{}, false
	}
	return a.Tokens.Read(token)
}

// clientAddress is the address of the connection. shortcut: behind a proxy all clients share its
// address, read a header of the proxy once there is one.
func clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
