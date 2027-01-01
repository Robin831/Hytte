package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/Robin831/Hytte/internal/encryption"
)

const (
	// watchedInterval is how often the history is copied from Plex, which
	// doesn't keep it forever. Opening the page copies it too.
	watchedInterval = 24 * time.Hour
	historyPage     = 500
	watchedShown    = 50
)

// Watched is something somebody finished on Plex.
type Watched struct {
	AccountID int64  `json:"account_id"`
	Person    string `json:"person"`
	Kind      string `json:"kind"` // episode or movie
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
	At        string `json:"at"`

	viewedAt  int64
	ratingKey string
}

// watchedDetail is the part that is stored encrypted.
type watchedDetail struct {
	Person string `json:"person"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

// plexItem is an episode, film or series as Plex lists it.
type plexItem struct {
	RatingKey string `json:"ratingKey"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Show      string `json:"grandparentTitle"`
	Season    int    `json:"parentIndex"`
	Number    int    `json:"index"`
	Year      int    `json:"year"`
	Released  string `json:"originallyAvailableAt"`

	AccountID int64 `json:"accountID"`
	ViewedAt  int64 `json:"viewedAt"`

	Duration   float64 `json:"duration"`
	Offset     float64 `json:"viewOffset"`
	Episodes   int     `json:"leafCount"`
	Seen       int     `json:"viewedLeafCount"`
	LastViewed int64   `json:"lastViewedAt"`
}

// names returns what to call the item and the line below it.
func (m *plexItem) names() (title, detail string) {
	if m.Type == "episode" {
		return m.Show, (&episode{Season: m.Season, Number: m.Number, Title: m.Title}).label()
	}
	if m.Year > 0 {
		return m.Title, strconv.Itoa(m.Year)
	}
	if len(m.Released) >= 4 {
		return m.Title, m.Released[:4]
	}
	return m.Title, ""
}

func (c *client) plexItems(ctx context.Context, path string, q url.Values) ([]plexItem, error) {
	var r struct {
		MediaContainer struct {
			Metadata []plexItem `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.call(ctx, "GET", path, q, nil, &r)
	return r.MediaContainer.Metadata, err
}

// syncWatched copies new history from Plex. It saves everything or nothing:
// stopping at known entries is only safe if nothing older can be missing.
func syncWatched(ctx context.Context, db *sql.DB) error {
	c, err := newClient(ctx, db, Plex)
	if err != nil {
		return err
	}
	var accounts struct {
		MediaContainer struct {
			Account []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"Account"`
		} `json:"MediaContainer"`
	}
	if err := c.call(ctx, "GET", "/accounts", nil, nil, &accounts); err != nil {
		return err
	}
	people := map[int64]string{}
	for _, a := range accounts.MediaContainer.Account {
		people[a.ID] = a.Name
	}

	var fresh []plexItem
	for start := 0; ; start += historyPage {
		page, err := c.plexItems(ctx, "/status/sessions/history/all", url.Values{
			"sort":                   {"viewedAt:desc"},
			"X-Plex-Container-Start": {strconv.Itoa(start)},
			"X-Plex-Container-Size":  {strconv.Itoa(historyPage)},
		})
		if err != nil {
			return err
		}
		known := 0
		for _, m := range page {
			var n int
			if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM media_watched WHERE viewed_at = ? AND account_id = ? AND rating_key = ?",
				m.ViewedAt, m.AccountID, m.RatingKey).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				known++
			} else if m.ViewedAt > 0 && (m.Type == "episode" || m.Type == "movie") {
				fresh = append(fresh, m)
			}
		}
		// Some servers ignore the page size and send everything at once.
		if len(page) != historyPage || known == len(page) {
			break
		}
	}
	if len(fresh) == 0 {
		return nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, m := range fresh {
		d := watchedDetail{Person: people[m.AccountID], Kind: m.Type}
		d.Title, d.Detail = m.names()
		plain, err := json.Marshal(d)
		if err != nil {
			return err
		}
		enc, err := encryption.EncryptField(string(plain))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO media_watched (viewed_at, account_id, rating_key, detail) VALUES (?, ?, ?, ?)",
			m.ViewedAt, m.AccountID, m.RatingKey, enc); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RunWatchedLoop copies the history at start and then daily until ctx ends.
func RunWatchedLoop(ctx context.Context, db *sql.DB) {
	ticker := time.NewTicker(watchedInterval)
	defer ticker.Stop()
	for {
		if err := syncWatched(ctx, db); err != nil && !errors.Is(err, errNotConfigured) && ctx.Err() == nil {
			log.Printf("media: copy watch history: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func scanWatched(rows *sql.Rows) (Watched, error) {
	var w Watched
	var enc string
	if err := rows.Scan(&w.viewedAt, &w.AccountID, &w.ratingKey, &enc); err != nil {
		return w, err
	}
	plain, err := encryption.DecryptField(enc)
	if err != nil {
		return w, err
	}
	var d watchedDetail
	if err := json.Unmarshal([]byte(plain), &d); err != nil {
		return w, err
	}
	w.Person, w.Kind, w.Title, w.Detail = d.Person, d.Kind, d.Title, d.Detail
	w.At = time.Unix(w.viewedAt, 0).UTC().Format(time.RFC3339)
	return w, nil
}

func queryWatched(ctx context.Context, db *sql.DB, query string, args ...any) ([]Watched, error) {
	rows, err := db.QueryContext(ctx, "SELECT viewed_at, account_id, rating_key, detail FROM media_watched "+query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Watched{}
	for rows.Next() {
		w, err := scanWatched(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Person is somebody with history on the server.
type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// watchedHandler lists who watched what, newest first. offset continues an
// earlier list; only a list from the top asks Plex for news.
func watchedHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, q := r.Context(), r.URL.Query()
		offset, _ := strconv.Atoi(q.Get("offset"))
		offset = max(offset, 0)
		problems := map[string]*Problem{}
		if offset == 0 {
			if err := syncWatched(ctx, db); err != nil {
				problems[Plex] = asProblem(err)
			}
		}
		where, args := "", []any{}
		if id := q.Get("account"); id != "" {
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				badRequest(w, "invalid id")
				return
			}
			where, args = "WHERE account_id = ? ", append(args, n)
		}
		list, err := queryWatched(ctx, db, where+"ORDER BY viewed_at DESC, account_id, rating_key LIMIT ? OFFSET ?", append(args, watchedShown+1, offset)...)
		var latest []Watched
		if err == nil {
			// The newest entry carries the person's current name.
			latest, err = queryWatched(ctx, db, `WHERE rowid IN (SELECT (SELECT rowid FROM media_watched b WHERE b.account_id = a.account_id
				ORDER BY viewed_at DESC LIMIT 1) FROM media_watched a GROUP BY a.account_id)`)
		}
		if err != nil {
			log.Printf("media: read watch history: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to read the history"})
			return
		}
		people := []Person{}
		for _, l := range latest {
			people = append(people, Person{l.AccountID, l.Person})
		}
		sort.Slice(people, func(i, j int) bool { return people[i].ID < people[j].ID })
		more := len(list) > watchedShown
		if more {
			list = list[:watchedShown]
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": list, "people": people, "more": more, "problems": problems})
	}
}

// Next is a film or episode to go on with.
type Next struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Progress int    `json:"progress"`           // percent; 0 is the next episode
	LeftMin  int    `json:"left_min,omitempty"` // minutes left of a started one
}

// Progress is a series somebody has started but not finished.
type Progress struct {
	Title    string `json:"title"`
	Seen     int    `json:"seen"`
	Episodes int    `json:"episodes"`
}

func (c *client) next(ctx context.Context) ([]Next, error) {
	items, err := c.plexItems(ctx, "/library/onDeck", nil)
	if err != nil {
		return nil, err
	}
	out := []Next{}
	for _, m := range items {
		n := Next{Kind: m.Type}
		n.Title, n.Detail = m.names()
		if m.Duration > 0 && m.Offset > 0 {
			n.Progress = max(1, min(100, int(100*m.Offset/m.Duration)))
			n.LeftMin = max(1, int((m.Duration-m.Offset)/60000))
		}
		out = append(out, n)
	}
	return out, nil
}

// started returns the series under way, last watched first.
func (c *client) started(ctx context.Context) ([]Progress, error) {
	var r struct {
		MediaContainer struct {
			Directory []struct {
				Key  string `json:"key"`
				Type string `json:"type"`
			} `json:"Directory"`
		} `json:"MediaContainer"`
	}
	if err := c.call(ctx, "GET", "/library/sections", nil, nil, &r); err != nil {
		return nil, err
	}
	var shows []plexItem
	for _, d := range r.MediaContainer.Directory {
		if d.Type != "show" {
			continue
		}
		items, err := c.plexItems(ctx, fmt.Sprintf("/library/sections/%s/all", url.PathEscape(d.Key)), url.Values{"type": {"2"}, "excludeFields": {"summary"}})
		if err != nil {
			return nil, err
		}
		for _, m := range items {
			if m.Seen > 0 && m.Seen < m.Episodes {
				shows = append(shows, m)
			}
		}
	}
	sort.SliceStable(shows, func(i, j int) bool { return shows[i].LastViewed > shows[j].LastViewed })
	out := []Progress{}
	for _, m := range shows {
		out = append(out, Progress{m.Title, m.Seen, m.Episodes})
	}
	return out, nil
}

// progressHandler is about the Plex account Hytte is signed in with; Plex
// doesn't tell it for others.
func progressHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next, started := []Next{}, []Progress{}
		problems := gather(r.Context(), db, map[string][]job{Plex: {
			func(ctx context.Context, c *client) error {
				n, err := c.next(ctx)
				if err == nil {
					next = n
				}
				return err
			},
			func(ctx context.Context, c *client) error {
				s, err := c.started(ctx)
				if err == nil {
					started = s
				}
				return err
			},
		}})
		writeJSON(w, http.StatusOK, map[string]any{"next": next, "series": started, "problems": problems})
	}
}
