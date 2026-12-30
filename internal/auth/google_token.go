package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Robin831/Hytte/internal/encryption"
)

// GoogleToken holds the OAuth2 tokens from Google for a user.
type GoogleToken struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	Expiry       time.Time
	Scopes       string
}

// IsExpired reports whether the access token needs refreshing.
// Tokens are considered expired 60 seconds before their actual expiry to
// avoid races with in-flight requests.
func (t *GoogleToken) IsExpired() bool {
	if t.Expiry.IsZero() {
		return false
	}
	return time.Now().After(t.Expiry.Add(-60 * time.Second))
}

// SaveGoogleToken encrypts and upserts the Google OAuth token for userID.
func SaveGoogleToken(db *sql.DB, userID int64, token *GoogleToken) error {
	if token == nil {
		return fmt.Errorf("SaveGoogleToken: token must not be nil")
	}
	encAccess, err := encryption.EncryptField(token.AccessToken)
	if err != nil {
		return fmt.Errorf("encrypt access token: %w", err)
	}
	encRefresh, err := encryption.EncryptField(token.RefreshToken)
	if err != nil {
		return fmt.Errorf("encrypt refresh token: %w", err)
	}

	expiry := ""
	if !token.Expiry.IsZero() {
		expiry = token.Expiry.UTC().Format(time.RFC3339)
	}
	now := time.Now().UTC().Format(time.RFC3339)

	_, err = db.Exec(`
		INSERT INTO google_tokens (user_id, access_token, refresh_token, token_type, expiry, scopes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			access_token  = excluded.access_token,
			refresh_token = CASE WHEN excluded.refresh_token = '' THEN google_tokens.refresh_token ELSE excluded.refresh_token END,
			token_type    = excluded.token_type,
			expiry        = excluded.expiry,
			scopes        = CASE WHEN excluded.scopes = '' THEN google_tokens.scopes ELSE excluded.scopes END,
			updated_at    = excluded.updated_at`,
		userID, encAccess, encRefresh, token.TokenType, expiry, token.Scopes, now,
	)
	return err
}

// LoadGoogleToken retrieves and decrypts the Google token for userID.
// Returns (nil, nil) if no token is stored.
func LoadGoogleToken(db *sql.DB, userID int64) (*GoogleToken, error) {
	var encAccess, encRefresh, tokenType, expiryStr, scopes string
	err := db.QueryRow(
		`SELECT access_token, refresh_token, token_type, expiry, scopes FROM google_tokens WHERE user_id = ?`,
		userID,
	).Scan(&encAccess, &encRefresh, &tokenType, &expiryStr, &scopes)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	accessToken, err := encryption.DecryptField(encAccess)
	if err != nil {
		return nil, fmt.Errorf("decrypt access token for user %d: %w", userID, err)
	}

	refreshToken, err := encryption.DecryptField(encRefresh)
	if err != nil {
		return nil, fmt.Errorf("decrypt refresh token for user %d: %w", userID, err)
	}

	var expiry time.Time
	if expiryStr != "" {
		if t, parseErr := time.Parse(time.RFC3339, expiryStr); parseErr == nil {
			expiry = t
		}
	}

	return &GoogleToken{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    tokenType,
		Expiry:       expiry,
		Scopes:       scopes,
	}, nil
}

// HasGoogleToken reports whether a Google token is stored for userID.
func HasGoogleToken(db *sql.DB, userID int64) (bool, error) {
	var count int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM google_tokens WHERE user_id = ?`,
		userID,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// scopesRevoked marks a token Google no longer accepts for the calendar.
const scopesRevoked = "revoked"

// GrantsCalendar reports whether a granted scope list covers everything the
// calendar features need.
func GrantsCalendar(scopes string) bool {
	granted := strings.Fields(scopes)
	for _, s := range CalendarScopes {
		if !slices.Contains(granted, s) {
			return false
		}
	}
	return true
}

// CalendarConnected reports whether the user has a stored Google token that
// can be used for their calendar. A token without recorded scopes (stored
// before refreshes kept them) counts until Google turns it down.
func CalendarConnected(db *sql.DB, userID int64) (bool, error) {
	var scopes string
	err := db.QueryRow(`SELECT scopes FROM google_tokens WHERE user_id = ?`, userID).Scan(&scopes)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return scopes == "" || GrantsCalendar(scopes), nil
}

// MarkCalendarRevoked records that Google turned the user's token down, so
// the calendar shows as not connected until they connect it again.
func MarkCalendarRevoked(db *sql.DB, userID int64) error {
	_, err := db.Exec(`UPDATE google_tokens SET scopes = ? WHERE user_id = ?`, scopesRevoked, userID)
	return err
}

// DeleteGoogleToken removes the stored Google token for userID.
func DeleteGoogleToken(db *sql.DB, userID int64) error {
	_, err := db.Exec(`DELETE FROM google_tokens WHERE user_id = ?`, userID)
	return err
}
