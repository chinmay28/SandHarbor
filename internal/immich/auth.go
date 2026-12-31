package immich

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// ErrBadLogin is a password that does not open the library.
var ErrBadLogin = errors.New("incorrect password")

// Sessions decides who may ask. Immich has users with an email address and a
// password each; a library behind this package has one owner, so the email is
// taken as typed and only the password is weighed.
type Sessions interface {
	// Login opens a session for the password and answers with its token, or
	// ErrBadLogin.
	Login(password string) (token string, err error)
	// Acquire marks a request as running under a token. ok is false for a
	// token that is unknown or has lapsed; otherwise release is called when
	// the request is over.
	Acquire(token string) (release func(), ok bool)
	// Peek reports whether a token names a live session, without counting
	// the asking as use: a page left open must not keep a library open.
	Peek(token string) bool
	// Logout ends the session a token names.
	Logout(token string)
}

// The names Immich gives a session token on the wire.
const (
	cookieAccessToken     = "immich_access_token"
	cookieAuthType        = "immich_auth_type"
	cookieIsAuthenticated = "immich_is_authenticated"

	headerUserToken    = "x-immich-user-token"
	headerSessionToken = "x-immich-session-token"
	querySessionKey    = "sessionKey"
)

// tokenOf reads the session token a request carries: a header from an app, a
// cookie from a browser, and the query for a picture an <img> asks for.
func tokenOf(r *http.Request) string {
	for _, name := range []string{headerUserToken, headerSessionToken} {
		if v := r.Header.Get(name); v != "" {
			return v
		}
	}
	if auth := r.Header.Get("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if c, err := r.Cookie(cookieAccessToken); err == nil && c.Value != "" {
		return c.Value
	}
	return r.URL.Query().Get(querySessionKey)
}

// setLoginCookies gives a browser the three cookies Immich's page expects:
// the token, which scripts cannot read, and two it can, which are how the
// page knows it is signed in before it has asked anything.
//
// SameSite=Strict, with the handler's own check of Origin on anything that
// changes something, is what keeps another site in the same browser from
// driving this API through the owner's cookie.
func setLoginCookies(w http.ResponseWriter, token string, secure bool) {
	for _, c := range []http.Cookie{
		{Name: cookieAccessToken, Value: token, HttpOnly: true},
		{Name: cookieAuthType, Value: "password", HttpOnly: true},
		{Name: cookieIsAuthenticated, Value: "true"},
	} {
		c.Path, c.Secure, c.SameSite = "/", secure, http.SameSiteStrictMode
		http.SetCookie(w, &c)
	}
}

func clearLoginCookies(w http.ResponseWriter, secure bool) {
	for _, name := range []string{cookieAccessToken, cookieAuthType, cookieIsAuthenticated} {
		http.SetCookie(w, &http.Cookie{
			Name: name, Path: "/", MaxAge: -1, Secure: secure, SameSite: http.SameSiteStrictMode,
			HttpOnly: name != cookieIsAuthenticated,
		})
	}
}

// sessionKey is where a request's context keeps the token of its session.
type sessionKey struct{}

// WithSession is ctx naming the session a request is made under. The handler
// does this for every request it passes to a Library; it is exported for a
// Library's own tests.
func WithSession(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, sessionKey{}, token)
}

// SessionOf is the token of the session a context names, or empty. It is the
// same token Sessions gave out, and is good as a key for what a Library keeps
// per session — which of them have unlocked the locked folder.
func SessionOf(ctx context.Context) string {
	token, _ := ctx.Value(sessionKey{}).(string)
	return token
}
