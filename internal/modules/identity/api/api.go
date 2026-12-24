// Package api is the HTTP side of identity: accounts and sessions.
package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/identity/domain"
)

type api struct {
	service *domain.Service
	tokens  auth.Tokens
}

// Routes lists what this module answers.
func Routes(service *domain.Service, callers httpapi.Callers, tokens auth.Tokens) httpapi.Routes {
	a := &api{service: service, tokens: tokens}
	return httpapi.Routes{
		"POST /v1/auth/register": a.register,
		"POST /v1/auth/login":    a.login,
		"POST /v1/auth/refresh":  a.refresh,
		"POST /v1/auth/logout":   a.logout,
		"GET /v1/me":             callers.SignedIn(a.me),
	}
}

const refreshCookie = "refresh_token"

func (a *api) register(w http.ResponseWriter, r *http.Request) error {
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	registration := domain.Registration{
		Email:       in.Email("email"),
		Password:    in.Secret("password", 12, 128),
		DisplayName: in.Text("display_name", 1, 80),
		Role:        in.OneOf("role", "learner", "instructor"),
		Address:     httpapi.ClientAddress(r),
	}
	if err := in.Check(); err != nil {
		return err
	}
	session, err := a.service.Register(r.Context(), registration)
	if err != nil {
		return err
	}
	return a.replySession(w, http.StatusCreated, session)
}

func (a *api) login(w http.ResponseWriter, r *http.Request) error {
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	email, password := in.Email("email"), in.Secret("password", 1, 128)
	if err := in.Check(); err != nil {
		return err
	}
	session, err := a.service.Login(r.Context(), email, password, httpapi.ClientAddress(r))
	if err != nil {
		return err
	}
	return a.replySession(w, http.StatusOK, session)
}

func (a *api) refresh(w http.ResponseWriter, r *http.Request) error {
	session, err := a.service.Refresh(r.Context(), refreshToken(r))
	if err != nil {
		return err
	}
	return a.replySession(w, http.StatusOK, session)
}

func (a *api) logout(w http.ResponseWriter, r *http.Request) error {
	if err := a.service.Logout(r.Context(), refreshToken(r)); err != nil {
		return err
	}
	setRefreshCookie(w, "", -1) // a negative age deletes the cookie
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *api) me(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	user, err := a.service.User(r.Context(), caller.UserID)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, user)
}

func (a *api) replySession(w http.ResponseWriter, status int, session domain.SignedIn) error {
	token, err := a.tokens.Issue(auth.Identity{UserID: session.User.ID, Role: session.User.Role, Name: session.User.DisplayName})
	if err != nil {
		return err
	}
	setRefreshCookie(w, session.RefreshToken, int(auth.RefreshTokenLife.Seconds()))
	return httpapi.Reply(w, status, struct {
		AccessToken string      `json:"access_token"`
		ExpiresIn   int         `json:"expires_in"`
		User        domain.User `json:"user"`
	}{token, int(auth.AccessTokenLife.Seconds()), session.User})
}

// setRefreshCookie keeps the token away from scripts, from other sites and from other paths.
func setRefreshCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookie,
		Value:    token,
		Path:     "/v1/auth",
		MaxAge:   maxAge,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}

// refreshToken returns "" without a cookie, and "" belongs to no session.
func refreshToken(r *http.Request) string {
	cookie, err := r.Cookie(refreshCookie)
	if err != nil {
		return ""
	}
	return cookie.Value
}
