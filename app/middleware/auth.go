package middleware

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/enchant97/hasty-paste/app/core"
	"github.com/enchant97/hasty-paste/app/database"
	"github.com/google/uuid"
)

const (
	AnonymousUsername         = "anonymous"
	ContextCurrentUsernameKey = "currentUsername"
	ContextCurrentUserIDKey   = "currentUserID"
	CookieAuthTokenName       = "AuthenticatedUser"
)

type AuthenticationProvider struct {
	secureMode  bool
	tokenSecret []byte
	dao         *core.DAO
}

func (m AuthenticationProvider) New(secureMode bool, tokenSecret []byte, dao *core.DAO) AuthenticationProvider {
	return AuthenticationProvider{secureMode: secureMode, tokenSecret: tokenSecret, dao: dao}
}

func (m *AuthenticationProvider) ProviderMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(CookieAuthTokenName)
		var currentUser database.User

		if err == nil { // possible authenticated user
			if userID, err := core.ParseAuthenticationToken(cookie.Value, m.tokenSecret); err != nil {
				// invalid authentication token
				m.ClearCookieAuthToken(w)
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			} else {
				// TODO add in-memory caching to this query with ttl
				if foundUser, err := m.dao.Queries.GetUserByID(context.Background(), userID); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						// unknown user
						m.ClearCookieAuthToken(w)
						http.Redirect(w, r, "/login", http.StatusSeeOther)

					} else {
						log.Println(err)
						http.Error(w, "Internal Server Error", http.StatusInternalServerError)
					}
					return
				} else {
					currentUser = foundUser
				}
			}
		} else { // anonymous user
			if foundUser, err := m.dao.Queries.GetUserByUsername(context.Background(), AnonymousUsername); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					// unknown user
					m.ClearCookieAuthToken(w)
					http.Redirect(w, r, "/login", http.StatusSeeOther)

				} else {
					log.Println(err)
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
				return
			} else {
				currentUser = foundUser
			}
		}

		ctx := context.WithValue(r.Context(), ContextCurrentUsernameKey, currentUser.Username)
		ctx = context.WithValue(ctx, ContextCurrentUserIDKey, currentUser.ID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (m *AuthenticationProvider) RequireAuthenticationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(ContextCurrentUsernameKey) == AnonymousUsername {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *AuthenticationProvider) RequireNoAuthenticationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(ContextCurrentUsernameKey) != AnonymousUsername {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *AuthenticationProvider) GetCurrentUsername(r *http.Request) string {
	return r.Context().Value(ContextCurrentUsernameKey).(string)
}

func (m *AuthenticationProvider) GetCurrentUserID(r *http.Request) uuid.UUID {
	return r.Context().Value(ContextCurrentUserIDKey).(uuid.UUID)
}

func (m *AuthenticationProvider) IsCurrentUserAnonymous(r *http.Request) bool {
	return m.GetCurrentUsername(r) == AnonymousUsername
}

func (m *AuthenticationProvider) SetCookieAuthToken(w http.ResponseWriter, token core.AuthenticationToken) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieAuthTokenName,
		Path:     "/",
		Value:    token.TokenContent,
		Expires:  token.ExpiresAt,
		HttpOnly: true,
		Secure:   m.secureMode,
	})
}

func (m *AuthenticationProvider) ClearCookieAuthToken(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieAuthTokenName,
		Path:     "/",
		Value:    "",
		Expires:  time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		HttpOnly: true,
		Secure:   m.secureMode,
	})
}
