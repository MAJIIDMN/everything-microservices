// Package auth issues and reads access tokens. Every module that serves requests needs it.
package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	AccessTokenLife  = 15 * time.Minute
	RefreshTokenLife = 30 * 24 * time.Hour

	issuer = "market"
)

// Identity is who is calling, as an access token states it.
type Identity struct {
	UserID uuid.UUID
	Role   string
	Name   string // modules store it next to what the user writes. It never changes
}

// Tokens issues access tokens: JWTs with an Ed25519 signature. Only the core can do that. A service
// that has to know who is calling gets a Reader. If somebody breaks into it, they can read tokens
// and still not make any.
type Tokens struct {
	Secret []byte
	Now    func() time.Time
}

// Reader checks access tokens with the public key.
type Reader struct {
	Key ed25519.PublicKey
	Now func() time.Time
}

func (t Tokens) privateKey() ed25519.PrivateKey {
	seed := sha256.Sum256(append([]byte("access tokens of the market\n"), t.Secret...))
	return ed25519.NewKeyFromSeed(seed[:])
}

// PublicKey is what a Reader needs. It is no secret.
func (t Tokens) PublicKey() ed25519.PublicKey {
	return t.privateKey().Public().(ed25519.PublicKey)
}

func (t Tokens) Reader() Reader { return Reader{Key: t.PublicKey(), Now: t.Now} }

type claims struct {
	jwt.RegisteredClaims
	Role string `json:"role"`
	Name string `json:"name"`
}

func (t Tokens) Issue(identity Identity) (string, error) {
	now := t.Now()
	return jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   identity.UserID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(AccessTokenLife)),
		},
		Role: identity.Role,
		Name: identity.Name,
	}).SignedString(t.privateKey())
}

// Read returns false for every token that this application did not issue or that is too old.
func (t Reader) Read(token string) (Identity, bool) {
	var found claims
	_, err := jwt.ParseWithClaims(token, &found,
		func(*jwt.Token) (any, error) { return t.Key, nil },
		// The token names an algorithm itself. Only ours counts, or "none" would be accepted.
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(t.Now),
	)
	if err != nil {
		return Identity{}, false
	}
	userID, err := uuid.Parse(found.Subject)
	if err != nil {
		return Identity{}, false
	}
	// Tokens of stage 1 have no name. Their owners refresh, as after any token that ran out.
	return Identity{UserID: userID, Role: found.Role, Name: found.Name}, found.Name != ""
}

// NewRefreshToken returns a random token with 130 bits. It means nothing by itself.
func NewRefreshToken() string { return rand.Text() }

// HashRefreshToken returns what the database keeps, so a copy of the database holds no tokens.
// A fast hash is enough: nobody can guess a random token.
func HashRefreshToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
