package domain

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/identity/store"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

const (
	loginAttempts     = 5   // for an account from one address
	guessesPerAddress = 100 // wrong passwords, for all accounts together
)

type User struct {
	ID          uuid.UUID `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
}

func showUser(user store.User) User {
	return User{ID: user.ID, Email: user.Email, DisplayName: user.DisplayName, Role: user.Role}
}

// SignedIn is a new session.
type SignedIn struct {
	User         User
	RefreshToken string
}

type Registration struct {
	Email, Password, DisplayName, Role string
	Address                            string // of the client, for the limit
}

func (s *Service) Register(ctx context.Context, r Registration) (SignedIn, error) {
	err := s.takeAttempt(ctx, limitKey("register", network(r.Address)), s.options.RegistrationsPerAddress)
	if err != nil {
		return SignedIn{}, err
	}
	// Outside of a transaction: hashing is slow and would hold a connection.
	hash, err := s.passwords.Hash(ctx, r.Password)
	if err != nil {
		return SignedIn{}, err
	}
	user := store.User{ID: messaging.NewID(), Email: r.Email, PasswordHash: hash,
		DisplayName: r.DisplayName, Role: r.Role, CreatedAt: s.module.Now()}
	var session SignedIn
	err = s.inTx(ctx, func(q *store.Queries) error {
		created, err := q.CreateUser(ctx, store.CreateUserParams(user))
		if err != nil {
			return err
		}
		if created == 0 {
			return problem.New(problem.EmailTaken)
		}
		session, err = s.startSession(ctx, q, user, messaging.NewID())
		return err
	})
	return session, err
}

func (s *Service) Login(ctx context.Context, email, password, address string) (SignedIn, error) {
	// Only wrong passwords count for the address: many people can share one. Guesses at the same moment
	// can pass this limit by a few.
	guesses := limitKey("guesses", network(address))
	if err := s.checkLimit(ctx, s.queries, guesses, guessesPerAddress); err != nil {
		return SignedIn{}, err
	}
	attempts := limitKey("login", email, network(address))
	if err := s.takeAttempt(ctx, attempts, loginAttempts); err != nil {
		return SignedIn{}, err
	}
	user, err := s.queries.UserByEmail(ctx, email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return SignedIn{}, err
	}
	// An unknown email has an empty hash here. It takes as long as a wrong password.
	valid, err := s.passwords.Verify(ctx, user.PasswordHash, password)
	if err != nil {
		return SignedIn{}, err
	}
	if !valid {
		if err := s.addHit(ctx, s.queries, guesses); err != nil {
			return SignedIn{}, err
		}
		return SignedIn{}, problem.New(problem.InvalidCredentials)
	}
	var session SignedIn
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.ClearRateLimit(ctx, attempts); err != nil {
			return err
		}
		session, err = s.startSession(ctx, q, user, messaging.NewID())
		return err
	})
	return session, err
}

// startSession stores a new refresh token. All tokens that follow from one login are a family.
func (s *Service) startSession(ctx context.Context, q *store.Queries, user store.User, family uuid.UUID) (SignedIn, error) {
	token := auth.NewRefreshToken()
	err := q.CreateRefreshToken(ctx, store.CreateRefreshTokenParams{
		ID:        messaging.NewID(),
		UserID:    user.ID,
		FamilyID:  family,
		TokenHash: auth.HashRefreshToken(token),
		ExpiresAt: s.module.Now().Add(auth.RefreshTokenLife),
	})
	return SignedIn{User: showUser(user), RefreshToken: token}, err
}

// Refresh swaps a token for a new one. A second use means that a copy exists, so the whole
// family ends.
func (s *Service) Refresh(ctx context.Context, token string) (SignedIn, error) {
	var session SignedIn
	valid := false
	err := s.inTx(ctx, func(q *store.Queries) error {
		found, user, err := lockToken(ctx, q, token)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		now := s.module.Now()
		if found.UsedAt != nil || !found.ExpiresAt.After(now) {
			return q.RevokeFamily(ctx, store.RevokeFamilyParams{Now: now, FamilyID: found.FamilyID})
		}
		if err := q.UseRefreshToken(ctx, store.UseRefreshTokenParams{Now: now, ID: found.ID}); err != nil {
			return err
		}
		valid = true
		session, err = s.startSession(ctx, q, user, found.FamilyID)
		return err
	})
	if err == nil && !valid {
		// Only now, after the commit: an error inside would undo the revocation.
		err = problem.New(problem.Unauthenticated)
	}
	return session, err
}

// lockToken finds a token and locks its user, so that two uses of one token take turns. The
// token is read again after the wait, because the first use has changed it.
func lockToken(ctx context.Context, q *store.Queries, token string) (store.RefreshToken, store.User, error) {
	hash := auth.HashRefreshToken(token)
	found, err := q.RefreshTokenByHash(ctx, hash)
	if err != nil {
		return found, store.User{}, err
	}
	user, err := q.LockUser(ctx, found.UserID)
	if err != nil {
		return found, user, err
	}
	found, err = q.RefreshTokenByHash(ctx, hash)
	return found, user, err
}

// Logout ends the session. An unknown token is no error: the session is over either way.
func (s *Service) Logout(ctx context.Context, token string) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		found, _, err := lockToken(ctx, q, token)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return q.RevokeFamily(ctx, store.RevokeFamilyParams{Now: s.module.Now(), FamilyID: found.FamilyID})
	})
}

func (s *Service) User(ctx context.Context, id uuid.UUID) (User, error) {
	user, err := s.queries.UserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, problem.New(problem.Unauthenticated)
	}
	return showUser(user), err
}

// DeleteExpired removes tokens and login attempts that no longer count.
func (s *Service) DeleteExpired(ctx context.Context) error {
	now := s.module.Now()
	if err := s.queries.DeleteExpiredTokens(ctx, now); err != nil {
		return err
	}
	return s.queries.DeleteRateLimitHits(ctx, now.Add(-rateLimitWindow))
}
