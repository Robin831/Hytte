// Package media administers the apps on Robin's media server from Hytte:
// Sonarr (series), Radarr (films), SABnzbd (downloads) and Plex (playback).
//
// Hytte talks to them with keys the browser never sees, and only for the
// specific things in handlers.go; there is no general pass-through.
package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Robin831/Hytte/internal/encryption"
)

const (
	Sonarr  = "sonarr"
	Radarr  = "radarr"
	Sabnzbd = "sabnzbd"
	Plex    = "plex"

	// login is the row holding the sign-in the hosting puts in front of the
	// apps; it is shared by all of them.
	login = "login"
	// plexClient is Hytte's own identity towards plex.tv.
	plexClient = "plex_client"
)

// Services lists the apps in the order they are shown.
var Services = []string{Sonarr, Radarr, Sabnzbd, Plex}

// Service is where an app lives and the key that opens it.
type Service struct {
	URL string `json:"url"`
	Key string `json:"key"`
}

// Login is the extra user name and password in front of the apps.
type Login struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// errNotConfigured means the app has no address yet.
var errNotConfigured = errors.New("not set up")

func isService(name string) bool {
	for _, s := range Services {
		if s == name {
			return true
		}
	}
	return false
}

// load reads one settings row into v; a missing row leaves v untouched.
func load(ctx context.Context, db *sql.DB, name string, v any) error {
	var enc string
	err := db.QueryRowContext(ctx, "SELECT config FROM media_settings WHERE name = ?", name).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	plain, err := encryption.DecryptField(enc)
	if err != nil {
		return fmt.Errorf("decrypt %s settings: %w", name, err)
	}
	return json.Unmarshal([]byte(plain), v)
}

func save(ctx context.Context, db *sql.DB, name string, v any) error {
	plain, err := json.Marshal(v)
	if err != nil {
		return err
	}
	enc, err := encryption.EncryptField(string(plain))
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO media_settings (name, config, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET config = excluded.config, updated_at = excluded.updated_at`,
		name, enc, time.Now().UTC().Format(time.RFC3339))
	return err
}

func remove(ctx context.Context, db *sql.DB, name string) error {
	_, err := db.ExecContext(ctx, "DELETE FROM media_settings WHERE name = ?", name)
	return err
}

// pagesInApps are the pages somebody is likely to copy an address from.
var pagesInApps = []string{"/settings/general", "/settings", "/config/general", "/config", "/calendar", "/queue", "/activity/queue", "/system/status", "/login", "/web/index.html", "/web"}

// cleanURL turns what was copied from the address bar into the app's address.
func cleanURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("the address is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("that is not a web address")
	}
	path := strings.TrimRight(u.Path, "/")
	for _, page := range pagesInApps {
		if rest, ok := strings.CutSuffix(path, page); ok {
			path = strings.TrimRight(rest, "/")
			break
		}
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}).String(), nil
}
