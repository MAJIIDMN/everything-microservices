package auth

import (
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ServiceTokenLife is short, because a caller makes a new token for each call. It also has a
// second task: a call that was stuck on its way for longer is refused, see EndLostAttempts of
// ordering.
const ServiceTokenLife = 30 * time.Second

// ServiceTokens proves to one service that another one is calling. It has nothing to do with
// users: the secret, the issuer and the audience differ, so neither token is any good as the
// other.
type ServiceTokens struct {
	Secret []byte
	Now    func() time.Time
}

// Issue returns a token that only the service named in audience accepts.
func (t ServiceTokens) Issue(from, audience string) (string, error) {
	now := t.Now()
	return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer:    from,
		Audience:  jwt.ClaimStrings{audience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(ServiceTokenLife)),
	}).SignedString(t.Secret)
}

// Valid tells whether the token comes from this caller, is meant for this audience and is fresh.
func (t ServiceTokens) Valid(token, from, audience string) bool {
	_, err := jwt.ParseWithClaims(token, &jwt.RegisteredClaims{},
		func(*jwt.Token) (any, error) { return t.Secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(from),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(t.Now),
	)
	return err == nil
}
