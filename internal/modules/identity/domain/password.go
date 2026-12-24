// Package domain holds the rules of identity: accounts, passwords and sessions.
package domain

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"runtime"

	"golang.org/x/crypto/argon2"
)

// The 19 MiB profile of OWASP for Argon2id.
const (
	argonMemory  = 19 * 1024 // KiB
	argonTime    = 2
	argonThreads = 1
	argonKeySize = 32
)

// Passwords hashes and checks passwords. A hash takes 19 MiB and a whole CPU core, so only as
// many run at once as there are cores. The others wait.
type Passwords struct {
	slots  chan struct{}
	nobody string // the hash of a password that nobody has
}

func NewPasswords() *Passwords {
	return &Passwords{
		slots:  make(chan struct{}, runtime.GOMAXPROCS(0)),
		nobody: hash(rand.Text(), []byte("salt of no user.")),
	}
}

// Hash returns the hash in the usual text form, with its parameters and salt.
func (p *Passwords) Hash(ctx context.Context, password string) (string, error) {
	if err := p.wait(ctx); err != nil {
		return "", err
	}
	defer p.done()
	salt := make([]byte, 16)
	_, _ = rand.Read(salt) // never fails
	return hash(password, salt), nil
}

// Verify tells whether the password fits the hash. Without a hash it does the same work, so the
// time does not reveal that an email has no account.
func (p *Passwords) Verify(ctx context.Context, passwordHash, password string) (bool, error) {
	if err := p.wait(ctx); err != nil {
		return false, err
	}
	defer p.done()
	stored := passwordHash
	if stored == "" {
		stored = p.nobody
	}
	var version, memory, time, threads uint32
	var rest string
	_, err := fmt.Sscanf(stored, "$argon2id$v=%d$m=%d,t=%d,p=%d$%s", &version, &memory, &time, &threads, &rest)
	if err != nil || version != argon2.Version || len(rest) != 22+1+43 {
		return false, fmt.Errorf("a stored password hash has an unknown form")
	}
	salt, saltErr := base64.RawStdEncoding.DecodeString(rest[:22])
	want, keyErr := base64.RawStdEncoding.DecodeString(rest[23:])
	if saltErr != nil || keyErr != nil {
		return false, fmt.Errorf("a stored password hash is not base64")
	}
	got := argon2.IDKey([]byte(password), salt, time, memory, uint8(threads), argonKeySize)
	return subtle.ConstantTimeCompare(got, want) == 1 && passwordHash != "", nil
}

func hash(password string, salt []byte) string {
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeySize)
	encode := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads, encode(salt), encode(key))
}

func (p *Passwords) wait(ctx context.Context) error {
	select {
	case p.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Passwords) done() { <-p.slots }
