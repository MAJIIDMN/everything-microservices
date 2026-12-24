package domain_test

import (
	"context"
	"errors"
	"testing"

	"github.com/MAJIIDMN/everything-microservices/internal/modules/identity/domain"
)

func TestOnlyTheRightPasswordFits(t *testing.T) {
	passwords := domain.NewPasswords()
	hash, err := passwords.Hash(t.Context(), "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, hash, password string
		want                 bool
	}{
		{"right", hash, "correct horse battery", true},
		{"wrong", hash, "correct horse", false},
		{"no account", "", "correct horse battery", false},
		{"cut off", "$argon2id$v=19$m=65536,t=2,p=1$c29tZXNhbHQ", "password", false},
	} {
		got, err := passwords.Verify(t.Context(), test.hash, test.password)
		if got != test.want || (err != nil) != (test.name == "cut off") {
			t.Errorf("%s: got %v, %v", test.name, got, err)
		}
	}
}

func TestWaitingForAPasswordEndsWithTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	passwords := domain.NewPasswords()
	// Both a free slot and an ended request are there, and select takes one at random. So try often.
	for range 100 {
		if _, err := passwords.Hash(ctx, "x"); err != nil {
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			return
		}
	}
	t.Error("an ended request never stopped the work")
}
