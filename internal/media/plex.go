package media

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Playing is something being watched on Plex.
type Playing struct {
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	User     string `json:"user,omitempty"`
	Player   string `json:"player,omitempty"`
	Paused   bool   `json:"paused"`
	Progress int    `json:"progress"` // percent
	// Converting is true while the server re-encodes the video for the player.
	Converting bool `json:"converting"`
}

func (c *client) playing(ctx context.Context) ([]Playing, error) {
	var r struct {
		MediaContainer struct {
			Metadata []struct {
				Type        string  `json:"type"`
				Title       string  `json:"title"`
				Show        string  `json:"grandparentTitle"`
				Season      int     `json:"parentIndex"`
				Number      int     `json:"index"`
				Year        int     `json:"year"`
				Duration    float64 `json:"duration"`
				Offset      float64 `json:"viewOffset"`
				Transcoding *struct {
					Video string `json:"videoDecision"`
				} `json:"TranscodeSession"`
				User struct {
					Title string `json:"title"`
				} `json:"User"`
				Player struct {
					Title string `json:"title"`
					State string `json:"state"`
				} `json:"Player"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if err := c.call(ctx, "GET", "/status/sessions", nil, nil, &r); err != nil {
		return nil, err
	}
	out := []Playing{}
	for _, m := range r.MediaContainer.Metadata {
		p := Playing{Title: m.Title, User: m.User.Title, Player: m.Player.Title, Paused: m.Player.State == "paused",
			Converting: m.Transcoding != nil && m.Transcoding.Video == "transcode"}
		if m.Show != "" {
			p.Title = m.Show
			p.Detail = m.Title
			if m.Type == "episode" {
				p.Detail = (&episode{Season: m.Season, Number: m.Number, Title: m.Title}).label()
			}
		} else if m.Year > 0 {
			p.Detail = fmt.Sprint(m.Year)
		}
		if m.Duration > 0 {
			p.Progress = min(100, int(100*m.Offset/m.Duration))
		}
		out = append(out, p)
	}
	return out, nil
}

// --- signing in with Plex --------------------------------------------------

// plexTV is replaced in tests.
var plexTV = "https://plex.tv"

// plexClientID identifies this Hytte to Plex; Plex ties the sign-in to it.
func plexClientID(ctx context.Context, db *sql.DB) (string, error) {
	var id string
	if err := load(ctx, db, plexClient, &id); err != nil || id != "" {
		return id, err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id = hex.EncodeToString(b)
	return id, save(ctx, db, plexClient, id)
}

func plexCall(ctx context.Context, method, path, clientID, token string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, normalTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, plexTV+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Product", "Hytte")
	req.Header.Set("X-Plex-Client-Identifier", clientID)
	if token != "" {
		req.Header.Set("X-Plex-Token", token)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return &Problem{Code: "unreachable", Detail: "plex.tv"}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 300 {
		return &Problem{Code: "rejected", Detail: fmt.Sprintf("plex.tv: HTTP %d", res.StatusCode)}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxReply)).Decode(out); err != nil {
		return &Problem{Code: "unexpected", Detail: "plex.tv"}
	}
	return nil
}

// PlexSignIn is a sign-in waiting for approval on Plex's own page.
type PlexSignIn struct {
	ID  int64  `json:"id"`
	URL string `json:"url"`
}

func startPlexSignIn(ctx context.Context, db *sql.DB) (*PlexSignIn, error) {
	clientID, err := plexClientID(ctx, db)
	if err != nil {
		return nil, err
	}
	var pin struct {
		ID   int64  `json:"id"`
		Code string `json:"code"`
	}
	if err := plexCall(ctx, "POST", "/api/v2/pins?strong=true", clientID, "", &pin); err != nil {
		return nil, err
	}
	q := url.Values{"clientID": {clientID}, "code": {pin.Code}, "context[device][product]": {"Hytte"}}
	return &PlexSignIn{ID: pin.ID, URL: "https://app.plex.tv/auth#?" + q.Encode()}, nil
}

// finishPlexSignIn reports whether the sign-in was approved, and if so saves
// the address and key of the user's own server.
func finishPlexSignIn(ctx context.Context, db *sql.DB, pinID int64) (bool, error) {
	clientID, err := plexClientID(ctx, db)
	if err != nil {
		return false, err
	}
	var pin struct {
		Token string `json:"authToken"`
	}
	if err := plexCall(ctx, "GET", fmt.Sprintf("/api/v2/pins/%d", pinID), clientID, "", &pin); err != nil {
		return false, err
	}
	if pin.Token == "" {
		return false, nil
	}
	var resources []struct {
		Provides    string `json:"provides"`
		Owned       bool   `json:"owned"`
		Token       string `json:"accessToken"`
		Connections []struct {
			URI   string `json:"uri"`
			Local bool   `json:"local"`
			Relay bool   `json:"relay"`
		} `json:"connections"`
	}
	if err := plexCall(ctx, "GET", "/api/v2/resources?includeHttps=1", clientID, pin.Token, &resources); err != nil {
		return false, err
	}
	for _, r := range resources {
		if !r.Owned || !strings.Contains(r.Provides, "server") {
			continue
		}
		for _, con := range r.Connections {
			if con.Local || con.Relay || !strings.HasPrefix(con.URI, "https://") {
				continue
			}
			c := &client{name: Plex, svc: Service{URL: strings.TrimRight(con.URI, "/"), Key: r.Token}}
			try, cancel := context.WithTimeout(ctx, 8*time.Second)
			_, err := c.version(try)
			cancel()
			if err == nil {
				return true, save(ctx, db, Plex, c.svc)
			}
		}
	}
	return false, &Problem{Code: "not_found", Detail: "no reachable Plex server on this account"}
}

// version asks an app what it is. It doubles as the connection test, so it
// uses a request that needs the key.
func (c *client) version(ctx context.Context) (string, error) {
	switch c.name {
	case Sabnzbd:
		q, err := c.sabQueue(ctx)
		if err != nil {
			return "", err
		}
		return "SABnzbd " + q.Version, nil
	case Plex:
		var r struct {
			MediaContainer struct {
				Name    string `json:"friendlyName"`
				Version string `json:"version"`
			} `json:"MediaContainer"`
		}
		if err := c.call(ctx, "GET", "/", nil, nil, &r); err != nil {
			return "", err
		}
		if r.MediaContainer.Version == "" {
			return "", &Problem{Code: "not_found"}
		}
		version, _, _ := strings.Cut(r.MediaContainer.Version, "-")
		return strings.TrimSpace("Plex " + version + " " + r.MediaContainer.Name), nil
	default:
		var r struct {
			App     string `json:"appName"`
			Version string `json:"version"`
		}
		if err := c.call(ctx, "GET", "/api/v3/system/status", nil, nil, &r); err != nil {
			return "", err
		}
		if r.Version == "" {
			return "", &Problem{Code: "not_found"}
		}
		if r.App != "" && !strings.EqualFold(r.App, c.name) {
			return "", &Problem{Code: "rejected", Detail: "this address is " + r.App}
		}
		return strings.TrimSpace(r.App + " " + r.Version), nil
	}
}
