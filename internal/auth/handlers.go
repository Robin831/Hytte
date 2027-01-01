package auth

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"

	"golang.org/x/oauth2"
)

// GoogleLoginHandler redirects the user to Google's OAuth consent screen.
func GoogleLoginHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := Config()
		if cfg.ClientID == "" {
			http.Error(w, "OAuth not configured", http.StatusServiceUnavailable)
			return
		}

		state, err := generateState()
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}

		http.SetCookie(w, &http.Cookie{
			Name:     "oauth_state",
			Value:    state,
			Path:     "/",
			MaxAge:   600,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   isSecure(),
		})

		// include_granted_scopes keeps what the user granted before (their
		// calendar connection survives a plain sign-in).
		opts := []oauth2.AuthCodeOption{
			oauth2.AccessTypeOffline,
			oauth2.SetAuthURLParam("include_granted_scopes", "true"),
		}
		q := r.URL.Query()
		// Where to go afterwards; the chat app on a phone must not end up on
		// the front page.
		if next := localPath(q.Get("next")); next != "/" {
			setNextCookie(w, next, 600)
		} else {
			setNextCookie(w, "", -1)
		}
		// Connecting the calendar (or an explicit re-consent) asks for the
		// calendar scopes and a fresh refresh token.
		if q.Get("calendar") == "1" || q.Get("prompt") == "consent" || q.Get("reauthorize") == "true" {
			cfg.Scopes = append(cfg.Scopes, CalendarScopes...)
			opts = append(opts, oauth2.SetAuthURLParam("prompt", "consent"))
		}

		http.Redirect(w, r, cfg.AuthCodeURL(state, opts...), http.StatusTemporaryRedirect)
	}
}

// GoogleCallbackHandler handles the OAuth callback from Google.
func GoogleCallbackHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Verify state parameter.
		stateCookie, err := r.Cookie("oauth_state")
		if err != nil || stateCookie.Value != r.URL.Query().Get("state") {
			http.Error(w, "invalid state", http.StatusBadRequest)
			return
		}

		// Clear the state cookie.
		http.SetCookie(w, &http.Cookie{
			Name:     "oauth_state",
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
		})

		// Check for errors from Google.
		if errParam := r.URL.Query().Get("error"); errParam != "" {
			http.Redirect(w, r, "/?error="+errParam, http.StatusTemporaryRedirect)
			return
		}

		code := r.URL.Query().Get("code")
		if code == "" {
			http.Error(w, "missing code", http.StatusBadRequest)
			return
		}

		cfg := Config()
		token, err := cfg.Exchange(r.Context(), code)
		if err != nil {
			log.Printf("OAuth exchange error: %v", err)
			http.Error(w, "failed to exchange token", http.StatusInternalServerError)
			return
		}

		// Fetch user info from Google.
		client := cfg.Client(r.Context(), token)
		resp, err := client.Get("https://www.googleapis.com/oauth2/v2/userinfo")
		if err != nil {
			log.Printf("Failed to fetch user info: %v", err)
			http.Error(w, "failed to get user info", http.StatusInternalServerError)
			return
		}
		defer resp.Body.Close()

		var userInfo struct {
			ID      string `json:"id"`
			Email   string `json:"email"`
			Name    string `json:"name"`
			Picture string `json:"picture"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&userInfo); err != nil {
			log.Printf("Failed to decode user info: %v", err)
			http.Error(w, "failed to parse user info", http.StatusInternalServerError)
			return
		}

		// Hytte is invite-only: an unknown Google account gets nothing — no
		// user, no session, no stored token.
		allowed, err := SignInAllowed(db, userInfo.ID, userInfo.Email)
		if err != nil {
			log.Printf("Failed to check invite list: %v", err)
			http.Error(w, "failed to sign in", http.StatusInternalServerError)
			return
		}
		if !allowed {
			log.Printf("Sign-in refused: Google account is not invited")
			http.Redirect(w, r, "/?error=not_invited", http.StatusTemporaryRedirect)
			return
		}

		// Upsert user in database.
		user, err := UpsertUser(db, userInfo.ID, userInfo.Email, userInfo.Name, userInfo.Picture)
		if err != nil {
			log.Printf("Failed to upsert user: %v", err)
			http.Error(w, "failed to save user", http.StatusInternalServerError)
			return
		}
		UseInvite(db, userInfo.Email)

		// The Google token is only used for the calendar. A plain sign-in
		// usually comes back without calendar access, and saving that token
		// would disconnect a calendar connected earlier.
		grantedScopes, _ := token.Extra("scope").(string)
		if GrantsCalendar(grantedScopes) {
			if err := SaveGoogleToken(db, user.ID, &GoogleToken{
				AccessToken:  token.AccessToken,
				RefreshToken: token.RefreshToken,
				TokenType:    token.TokenType,
				Expiry:       token.Expiry,
				Scopes:       grantedScopes,
			}); err != nil {
				// Non-fatal: the user can still log in, calendar features just
				// won't work until the calendar is connected again.
				log.Printf("Failed to save Google token for user %d: %v", user.ID, err)
			}
		}

		// Create session.
		sessionToken, expiresAt, err := CreateSessionForRequest(db, user.ID, r)
		if err != nil {
			log.Printf("Failed to create session: %v", err)
			http.Error(w, "failed to create session", http.StatusInternalServerError)
			return
		}

		setSessionCookie(w, sessionToken, expiresAt)

		next := "/"
		if c, err := r.Cookie(nextCookie); err == nil {
			if v, err := url.QueryUnescape(c.Value); err == nil {
				next = localPath(v)
			}
			setNextCookie(w, "", -1)
		}
		http.Redirect(w, r, next, http.StatusTemporaryRedirect)
	}
}

// MeHandler returns the currently authenticated user's info, including their
// feature map so the frontend knows which features are accessible.
func MeHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := UserFromContext(r.Context())
		if user == nil {
			writeJSON(w, http.StatusOK, map[string]any{"user": nil})
			return
		}

		features, err := GetUserFeatures(db, user.ID, user.IsAdmin)
		if err != nil {
			log.Printf("Failed to load features for user %d: %v", user.ID, err)
			// Fall back to defaults so the UI degrades gracefully instead of
			// treating all features as disabled.
			features = make(map[string]bool, len(FeatureDefaults))
			maps.Copy(features, FeatureDefaults)
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"user":     user,
			"features": features,
		})
	}
}

// LogoutHandler clears the session.
func LogoutHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie("session")
		if err == nil {
			DeleteSession(db, cookie.Value)
		}

		http.SetCookie(w, &http.Cookie{
			Name:     "session",
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   isSecure(),
		})

		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

const nextCookie = "oauth_next"

func setNextCookie(w http.ResponseWriter, next string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     nextCookie,
		Value:    url.QueryEscape(next),
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecure(),
	})
}

// localPath returns next if it is a path on this site, otherwise "/", so a
// crafted sign-in link can't send anyone elsewhere.
func localPath(next string) string {
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || !strings.HasPrefix(u.Path, "/") ||
		strings.HasPrefix(u.Path, "//") || strings.HasPrefix(u.Path, "/api/") || strings.ContainsAny(next, "\\\r\n\t") {
		return "/"
	}
	return next
}

func generateState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate state: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func isSecure() bool {
	return os.Getenv("SECURE_COOKIES") == "true"
}
