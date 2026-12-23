package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

const refreshCookie = "refresh_token"

func (a *API) register(w http.ResponseWriter, r *http.Request) error {
	in, err := readBody(w, r, smallBody)
	if err != nil {
		return err
	}
	registration := service.Registration{
		Email:       in.email("email"),
		Password:    in.secret("password", 12, 128),
		DisplayName: in.text("display_name", 1, 80),
		Role:        in.oneOf("role", "learner", "instructor"),
		Address:     clientAddress(r),
	}
	if err := in.check(); err != nil {
		return err
	}
	session, err := a.Service.Register(r.Context(), registration)
	if err != nil {
		return err
	}
	return a.replySession(w, http.StatusCreated, session)
}

func (a *API) login(w http.ResponseWriter, r *http.Request) error {
	in, err := readBody(w, r, smallBody)
	if err != nil {
		return err
	}
	email, password := in.email("email"), in.secret("password", 1, 128)
	if err := in.check(); err != nil {
		return err
	}
	session, err := a.Service.Login(r.Context(), email, password, clientAddress(r))
	if err != nil {
		return err
	}
	return a.replySession(w, http.StatusOK, session)
}

func (a *API) refresh(w http.ResponseWriter, r *http.Request) error {
	session, err := a.Service.Refresh(r.Context(), refreshToken(r))
	if err != nil {
		return err
	}
	return a.replySession(w, http.StatusOK, session)
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) error {
	if err := a.Service.Logout(r.Context(), refreshToken(r)); err != nil {
		return err
	}
	setRefreshCookie(w, "", -1) // a negative age deletes the cookie
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (a *API) me(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	user, err := a.Service.User(r.Context(), caller.UserID)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, user)
}

func (a *API) replySession(w http.ResponseWriter, status int, session service.SignedIn) error {
	token, err := a.Tokens.Issue(auth.Identity{UserID: session.User.ID, Role: session.User.Role})
	if err != nil {
		return err
	}
	setRefreshCookie(w, session.RefreshToken, int(auth.RefreshTokenLife.Seconds()))
	return reply(w, status, struct {
		AccessToken string       `json:"access_token"`
		ExpiresIn   int          `json:"expires_in"`
		User        service.User `json:"user"`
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
