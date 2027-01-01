package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("media: write reply: %v", err)
	}
}

func badRequest(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
}

// writeProblem passes on what went wrong with an app.
func writeProblem(w http.ResponseWriter, err error) {
	p := asProblem(err)
	if p.Code == "unexpected" {
		log.Printf("media: %v", err)
	}
	writeJSON(w, http.StatusBadGateway, map[string]any{"error": p.Error(), "problem": p})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(v); err != nil {
		badRequest(w, "invalid JSON")
		return false
	}
	return true
}

// RegisterRoutes mounts the API. The caller must require an admin.
func RegisterRoutes(r chi.Router, db *sql.DB) {
	r.Get("/media/settings", settingsHandler(db))
	r.Put("/media/settings/login", saveLoginHandler(db))
	r.Put("/media/settings/{service}", saveServiceHandler(db))
	r.Delete("/media/settings/{service}", removeServiceHandler(db))
	r.Post("/media/settings/{service}/test", testHandler(db))
	r.Post("/media/plex/sign-in", plexStartHandler(db))
	r.Post("/media/plex/sign-in/{id}", plexFinishHandler(db))

	r.Get("/media/downloads", downloadsHandler(db))
	r.Post("/media/downloads", downloadActionHandler(db))
	r.Get("/media/overview", overviewHandler(db))

	r.Get("/media/search", searchHandler(db))
	r.Get("/media/options", optionsHandler(db))
	r.Post("/media/add", addHandler(db))

	r.Get("/media/missing", missingHandler(db))
	r.Post("/media/missing/search", searchNowHandler(db))
	r.Get("/media/releases", releasesHandler(db))
	r.Get("/media/watched", watchedHandler(db))
	r.Get("/media/progress", progressHandler(db))
	r.Post("/media/releases", grabHandler(db))
}

// --- settings ---------------------------------------------------------------

type serviceInfo struct {
	Service string `json:"service"`
	URL     string `json:"url"`
	HasKey  bool   `json:"has_key"`
}

func settingsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out := struct {
			Services    []serviceInfo `json:"services"`
			Username    string        `json:"username"`
			HasPassword bool          `json:"has_password"`
		}{Services: []serviceInfo{}}
		for _, name := range Services {
			var s Service
			if err := load(r.Context(), db, name, &s); err != nil {
				log.Printf("media: load %s: %v", name, err)
			}
			out.Services = append(out.Services, serviceInfo{name, s.URL, s.Key != ""})
		}
		var l Login
		if err := load(r.Context(), db, login, &l); err != nil {
			log.Printf("media: load login: %v", err)
		}
		out.Username, out.HasPassword = l.Username, l.Password != ""
		writeJSON(w, http.StatusOK, out)
	}
}

func saveLoginHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in, old Login
		if !decode(w, r, &in) {
			return
		}
		in.Username = strings.TrimSpace(in.Username)
		if err := load(r.Context(), db, login, &old); err != nil {
			log.Printf("media: load login: %v", err)
		}
		if in.Password == "" && in.Username == old.Username {
			in.Password = old.Password // left blank: keep it
		}
		var err error
		if in.Username == "" {
			err = remove(r.Context(), db, login)
		} else {
			err = save(r.Context(), db, login, in)
		}
		finishSave(w, err)
	}
}

func saveServiceHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := chi.URLParam(r, "service")
		if !isService(name) {
			badRequest(w, "unknown app")
			return
		}
		var in, old Service
		if !decode(w, r, &in) {
			return
		}
		address, err := cleanURL(in.URL)
		if err != nil {
			badRequest(w, err.Error())
			return
		}
		in.URL, in.Key = address, strings.TrimSpace(in.Key)
		if err := load(r.Context(), db, name, &old); err != nil {
			log.Printf("media: load %s: %v", name, err)
		}
		if in.Key == "" {
			// Keep the saved key, but never hand it to another server.
			if old.Key == "" || hostOf(old.URL) != hostOf(in.URL) {
				badRequest(w, "the API key is missing")
				return
			}
			in.Key = old.Key
		}
		finishSave(w, save(r.Context(), db, name, in))
	}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func removeServiceHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := chi.URLParam(r, "service")
		if !isService(name) {
			badRequest(w, "unknown app")
			return
		}
		finishSave(w, remove(r.Context(), db, name))
	}
}

func finishSave(w http.ResponseWriter, err error) {
	if err != nil {
		log.Printf("media: save settings: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func testHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := chi.URLParam(r, "service")
		if !isService(name) {
			badRequest(w, "unknown app")
			return
		}
		out := struct {
			OK      bool     `json:"ok"`
			Version string   `json:"version,omitempty"`
			Problem *Problem `json:"problem,omitempty"`
		}{}
		c, err := newClient(r.Context(), db, name)
		if err == nil {
			out.Version, err = c.version(r.Context())
		}
		if err != nil {
			out.Problem = asProblem(err)
		}
		out.OK = err == nil
		writeJSON(w, http.StatusOK, out)
	}
}

func plexStartHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, err := startPlexSignIn(r.Context(), db)
		if err != nil {
			writeProblem(w, err)
			return
		}
		writeJSON(w, http.StatusOK, s)
	}
}

func plexFinishHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			badRequest(w, "invalid id")
			return
		}
		done, err := finishPlexSignIn(r.Context(), db, id)
		if err != nil {
			writeProblem(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"done": done})
	}
}

// --- what is going on -------------------------------------------------------

// gather runs the given jobs at once, each for an app that may not be set up,
// and collects what went wrong by app.
func gather(ctx context.Context, db *sql.DB, jobs map[string][]func(context.Context, *client) error) map[string]*Problem {
	problems := map[string]*Problem{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, fns := range jobs {
		c, err := newClient(ctx, db, name)
		if err != nil {
			mu.Lock()
			problems[name] = asProblem(err)
			mu.Unlock()
			continue
		}
		for _, fn := range fns {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := fn(ctx, c); err != nil {
					mu.Lock()
					problems[name] = asProblem(err)
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	return problems
}

type job = func(context.Context, *client) error

func downloadsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var (
			q     *sabQueue
			h     *sabHistory
			shows []arrQueueItem
			films []arrQueueItem
		)
		problems := gather(r.Context(), db, map[string][]job{
			Sabnzbd: {
				func(ctx context.Context, c *client) (err error) { q, err = c.sabQueue(ctx); return },
				func(ctx context.Context, c *client) (err error) { h, err = c.sabHistory(ctx); return },
			},
			Sonarr: {func(ctx context.Context, c *client) (err error) { shows, err = c.arrQueue(ctx); return }},
			Radarr: {func(ctx context.Context, c *client) (err error) { films, err = c.arrQueue(ctx); return }},
			Plex:   nil, // nothing to ask, but the page wants to know if it is set up
		})
		d := mergeDownloads(q, h, map[string][]arrQueueItem{Sonarr: shows, Radarr: films})
		d.Problems = problems
		writeJSON(w, http.StatusOK, d)
	}
}

func overviewHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		from := time.Now().Add(-24 * time.Hour)
		to := from.AddDate(0, 0, 15)
		var (
			shows, films         []Title
			showDisks, filmDisks []Disk
			sabDisks             []Disk
			playing              = []Playing{}
		)
		problems := gather(r.Context(), db, map[string][]job{
			Sonarr: {
				func(ctx context.Context, c *client) (err error) { shows, err = c.upcoming(ctx, from, to); return },
				func(ctx context.Context, c *client) (err error) { showDisks, err = c.disks(ctx); return },
			},
			Radarr: {
				func(ctx context.Context, c *client) (err error) { films, err = c.upcoming(ctx, from, to); return },
				func(ctx context.Context, c *client) (err error) { filmDisks, err = c.disks(ctx); return },
			},
			Sabnzbd: {func(ctx context.Context, c *client) error {
				q, err := c.sabQueue(ctx)
				if err == nil {
					sabDisks = mergeDownloads(q, nil, nil).disks
				}
				return err
			}},
			Plex: {func(ctx context.Context, c *client) error {
				p, err := c.playing(ctx)
				if err == nil {
					playing = p
				}
				return err
			}},
		})
		upcoming := append(append([]Title{}, shows...), films...)
		sort.SliceStable(upcoming, func(i, j int) bool { return upcoming[i].Date < upcoming[j].Date })
		disks := mergeDisks(showDisks, filmDisks)
		if len(disks) == 0 {
			disks = mergeDisks(sabDisks)
		}
		writeJSON(w, http.StatusOK, map[string]any{"upcoming": upcoming, "disks": disks, "playing": playing, "problems": problems})
	}
}

// sabID matches SABnzbd's ids. A comma or "all" would reach further than one
// download.
var sabID = regexp.MustCompile(`^SABnzbd_nzo_[A-Za-z0-9_-]{1,64}$`)

var sabPriorities = map[string]string{"low": "-1", "normal": "0", "high": "1"}

func downloadActionHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action   string `json:"action"`
			ID       string `json:"id"`
			Source   string `json:"source"`
			SourceID int64  `json:"source_id"`
			Priority string `json:"priority"`
			// Another makes the app look for a different version instead.
			Another bool `json:"another"`
		}
		if !decode(w, r, &in) {
			return
		}
		all := in.Action == "pause_all" || in.Action == "resume_all"
		fromSource := (in.Source == Sonarr || in.Source == Radarr) && in.SourceID > 0
		if !all && !sabID.MatchString(in.ID) && !(in.Action == "remove" && fromSource && in.ID == "") {
			badRequest(w, "unknown download")
			return
		}

		app, run := Sabnzbd, job(nil)
		sab := func(params url.Values) job {
			return func(ctx context.Context, c *client) error { return c.sab(ctx, params, nil) }
		}
		switch in.Action {
		case "pause_all":
			run = sab(url.Values{"mode": {"pause"}})
		case "resume_all":
			run = sab(url.Values{"mode": {"resume"}})
		case "pause", "resume":
			run = sab(url.Values{"mode": {"queue"}, "name": {in.Action}, "value": {in.ID}})
		case "top":
			run = sab(url.Values{"mode": {"switch"}, "value": {in.ID}, "value2": {"0"}})
		case "priority":
			p, ok := sabPriorities[in.Priority]
			if !ok {
				badRequest(w, "unknown priority")
				return
			}
			run = sab(url.Values{"mode": {"queue"}, "name": {"priority"}, "value": {in.ID}, "value2": {p}})
		case "retry":
			run = sab(url.Values{"mode": {"retry"}, "value": {in.ID}})
		case "remove":
			if fromSource {
				app = in.Source
				run = func(ctx context.Context, c *client) error {
					return c.call(ctx, "DELETE", "/api/v3/queue/"+strconv.FormatInt(in.SourceID, 10), url.Values{
						"removeFromClient": {"true"},
						"blocklist":        {strconv.FormatBool(in.Another)},
						"skipRedownload":   {strconv.FormatBool(!in.Another)},
					}, nil, nil)
				}
				break
			}
			run = sab(url.Values{"mode": {"queue"}, "name": {"delete"}, "value": {in.ID}, "del_files": {"1"}})
		case "remove_failed":
			run = sab(url.Values{"mode": {"history"}, "name": {"delete"}, "value": {in.ID}, "del_files": {"1"}})
		default:
			badRequest(w, "unknown action")
			return
		}
		c, err := newClient(r.Context(), db, app)
		if err == nil {
			err = run(r.Context(), c)
		}
		if err != nil {
			writeProblem(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// --- finding things ---------------------------------------------------------

// appFor maps what the page calls things to the app that handles them.
func appFor(kind string) string {
	switch kind {
	case "series", "episode":
		return Sonarr
	case "movie":
		return Radarr
	}
	return ""
}

// withApp runs fn against the app for kind and writes its result.
func withApp[T any](w http.ResponseWriter, r *http.Request, db *sql.DB, kind string, fn func(context.Context, *client) (T, error)) {
	app := appFor(kind)
	if app == "" {
		badRequest(w, "unknown kind")
		return
	}
	c, err := newClient(r.Context(), db, app)
	if err != nil {
		writeProblem(w, err)
		return
	}
	out, err := fn(r.Context(), c)
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

var ok = map[string]bool{"ok": true}

func searchHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		term := strings.TrimSpace(r.URL.Query().Get("q"))
		if term == "" || len(term) > 200 {
			badRequest(w, "nothing to search for")
			return
		}
		withApp(w, r, db, r.URL.Query().Get("kind"), func(ctx context.Context, c *client) (map[string]any, error) {
			found, err := c.search(ctx, term)
			return map[string]any{"results": found}, err
		})
	}
}

func optionsHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		withApp(w, r, db, r.URL.Query().Get("kind"), func(ctx context.Context, c *client) (*Options, error) { return c.options(ctx) })
	}
}

func addHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Kind string `json:"kind"`
			Add
		}
		if !decode(w, r, &in) {
			return
		}
		if in.Monitor == "" {
			in.Monitor = "all"
		}
		if in.ExternalID <= 0 || in.ProfileID <= 0 || in.Folder == "" ||
			(in.Monitor != "all" && in.Monitor != "future" && in.Monitor != "firstSeason") {
			badRequest(w, "invalid choice")
			return
		}
		withApp(w, r, db, in.Kind, func(ctx context.Context, c *client) (map[string]bool, error) { return ok, c.add(ctx, in.Add) })
	}
}

func missingHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		shows, films := []Title{}, []Title{}
		var showCount, filmCount int
		problems := gather(r.Context(), db, map[string][]job{
			Sonarr: {func(ctx context.Context, c *client) error {
				list, n, err := c.missing(ctx)
				if err == nil {
					shows, showCount = list, n
				}
				return err
			}},
			Radarr: {func(ctx context.Context, c *client) error {
				list, n, err := c.missing(ctx)
				if err == nil {
					films, filmCount = list, n
				}
				return err
			}},
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"episodes": shows, "episode_count": showCount, "movies": films, "movie_count": filmCount, "problems": problems,
		})
	}
}

func searchNowHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Kind string `json:"kind"`
			ID   int64  `json:"id"`
		}
		if !decode(w, r, &in) {
			return
		}
		withApp(w, r, db, in.Kind, func(ctx context.Context, c *client) (map[string]bool, error) { return ok, c.searchNow(ctx, in.ID) })
	}
}

func releasesHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if err != nil || id <= 0 {
			badRequest(w, "invalid id")
			return
		}
		withApp(w, r, db, r.URL.Query().Get("kind"), func(ctx context.Context, c *client) (map[string]any, error) {
			rs, err := c.releases(ctx, id)
			if errors.Is(r.Context().Err(), context.Canceled) {
				return nil, &Problem{Code: "unreachable", Detail: "canceled"}
			}
			return map[string]any{"releases": rs}, err
		})
	}
}

func grabHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Kind      string `json:"kind"`
			GUID      string `json:"guid"`
			IndexerID int64  `json:"indexer_id"`
		}
		if !decode(w, r, &in) {
			return
		}
		if in.GUID == "" {
			badRequest(w, "unknown release")
			return
		}
		withApp(w, r, db, in.Kind, func(ctx context.Context, c *client) (map[string]bool, error) {
			return ok, c.grab(ctx, in.GUID, in.IndexerID)
		})
	}
}
