package auth

import (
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
}

// Tokens issues and reads access tokens: JWTs with HMAC-SHA256.
type Tokens struct {
	Secret []byte
	Now    func() time.Time
}

type claims struct {
	jwt.RegisteredClaims
	Role string `json:"role"`
}

func (t Tokens) Issue(identity Identity) (string, error) {
	now := t.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   identity.UserID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(AccessTokenLife)),
		},
		Role: identity.Role,
	}).SignedString(t.Secret)
}

// Read returns false for every token that this application did not issue or that is too old.
func (t Tokens) Read(token string) (Identity, bool) {
	var found claims
	_, err := jwt.ParseWithClaims(token, &found,
		func(*jwt.Token) (any, error) { return t.Secret, nil },
		// The token names an algorithm itself. Only ours counts, or "none" would be accepted.
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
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
	return Identity{UserID: userID, Role: found.Role}, true
}

// NewRefreshToken returns a random token with 130 bits. It means nothing by itself.
func NewRefreshToken() string { return rand.Text() }

// HashRefreshToken returns what the database keeps, so a copy of the database holds no tokens.
// A fast hash is enough: nobody can guess a random token.
func HashRefreshToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
