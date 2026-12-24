package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	now     = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock   = func() time.Time { return now }
	tokens  = Tokens{Secret: []byte("only for tests, 32 bytes or more"), Now: clock}
	service = ServiceTokens{Secret: []byte("for services in tests, 32 bytes or more"), Now: clock}
	ada     = Identity{UserID: uuid.MustParse("01890000-0000-7000-8000-000000000000"), Role: "learner", Name: "Ada"}
)

// No change to a token makes it say something else.
func FuzzToken(f *testing.F) {
	good, err := tokens.Issue(ada)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(good)
	f.Add(good + "=")
	f.Add(strings.ToUpper(good))
	f.Add("eyJhbGciOiJub25lIn0." + strings.Split(good, ".")[1] + ".")
	f.Add("..")
	f.Fuzz(func(t *testing.T, token string) {
		if identity, ok := tokens.Reader().Read(token); ok && identity != ada {
			t.Errorf("%q is accepted as %v", token, identity)
		}
		if service.Valid(token, "core", "payments") {
			t.Errorf("%q is accepted as a service", token)
		}
	})
}
