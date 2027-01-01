package media

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type series struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	TvdbID int64  `json:"tvdbId"`
}

type episode struct {
	ID      int64   `json:"id"`
	Title   string  `json:"title"`
	Season  int     `json:"seasonNumber"`
	Number  int     `json:"episodeNumber"`
	Airs    string  `json:"airDateUtc"`
	HasFile bool    `json:"hasFile"`
	Series  *series `json:"series"`
}

func (e *episode) label() string {
	return strings.TrimSuffix(fmt.Sprintf("S%02dE%02d · %s", e.Season, e.Number, e.Title), " · ")
}

type movie struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Year     int    `json:"year"`
	TmdbID   int64  `json:"tmdbId"`
	HasFile  bool   `json:"hasFile"`
	Cinema   string `json:"inCinemas"`
	Digital  string `json:"digitalRelease"`
	Physical string `json:"physicalRelease"`
}

func (m *movie) year() string {
	if m.Year == 0 {
		return ""
	}
	return strconv.Itoa(m.Year)
}

// Title is an episode or a film that is coming, or missing.
type Title struct {
	Kind   string `json:"kind"` // episode or movie
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Date is when it airs or comes out.
	Date string `json:"date,omitempty"`
	// Release tells films apart: cinema, digital or physical.
	Release string `json:"release,omitempty"`
	HasFile bool   `json:"has_file"`
}

func episodeTitle(e *episode) Title {
	t := Title{Kind: "episode", ID: e.ID, Detail: e.label(), Date: e.Airs, HasFile: e.HasFile}
	if e.Series != nil {
		t.Title = e.Series.Title
	}
	return t
}

// upcoming returns what airs or is released between from and to.
func (c *client) upcoming(ctx context.Context, from, to time.Time) ([]Title, error) {
	q := url.Values{"start": {from.UTC().Format(time.RFC3339)}, "end": {to.UTC().Format(time.RFC3339)}}
	out := []Title{}
	if c.name == Sonarr {
		q.Set("includeSeries", "true")
		var eps []episode
		if err := c.call(ctx, "GET", "/api/v3/calendar", q, nil, &eps); err != nil {
			return nil, err
		}
		for i := range eps {
			out = append(out, episodeTitle(&eps[i]))
		}
		return out, nil
	}
	var movies []movie
	if err := c.call(ctx, "GET", "/api/v3/calendar", q, nil, &movies); err != nil {
		return nil, err
	}
	for _, m := range movies {
		// A film is listed for any of its three dates; show the ones that fall
		// in the period.
		for _, r := range []struct{ kind, date string }{{"cinema", m.Cinema}, {"digital", m.Digital}, {"physical", m.Physical}} {
			if at, err := time.Parse(time.RFC3339, r.date); err == nil && !at.Before(from) && at.Before(to) {
				out = append(out, Title{Kind: "movie", ID: m.ID, Title: m.Title, Detail: m.year(), Date: r.date, Release: r.kind, HasFile: m.HasFile})
			}
		}
	}
	return out, nil
}

// missing returns wanted episodes or films without a file, newest first.
func (c *client) missing(ctx context.Context) ([]Title, int, error) {
	q := url.Values{"page": {"1"}, "pageSize": {"50"}, "monitored": {"true"}, "sortDirection": {"descending"}}
	out := []Title{}
	if c.name == Sonarr {
		q.Set("includeSeries", "true")
		q.Set("sortKey", "episodes.airDateUtc")
		var r struct {
			Total   int       `json:"totalRecords"`
			Records []episode `json:"records"`
		}
		if err := c.call(ctx, "GET", "/api/v3/wanted/missing", q, nil, &r); err != nil {
			return nil, 0, err
		}
		for i := range r.Records {
			out = append(out, episodeTitle(&r.Records[i]))
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].Date > out[j].Date })
		return out, r.Total, nil
	}
	var r struct {
		Total   int     `json:"totalRecords"`
		Records []movie `json:"records"`
	}
	if err := c.call(ctx, "GET", "/api/v3/wanted/missing", q, nil, &r); err != nil {
		return nil, 0, err
	}
	for _, m := range r.Records {
		date := m.Digital
		if date == "" {
			date = m.Cinema
		}
		out = append(out, Title{Kind: "movie", ID: m.ID, Title: m.Title, Detail: m.year(), Date: date})
	}
	return out, r.Total, nil
}

// Disk is one file system on the media server.
type Disk struct {
	Label   string  `json:"label"`
	FreeGB  float64 `json:"free_gb"`
	TotalGB float64 `json:"total_gb"`
}

// disks returns the disks that hold the library. On shared hosting the app
// lists every disk of the machine, most of them other customers'.
func (c *client) disks(ctx context.Context) ([]Disk, error) {
	var ds []struct {
		Path  string  `json:"path"`
		Label string  `json:"label"`
		Free  float64 `json:"freeSpace"`
		Total float64 `json:"totalSpace"`
	}
	if err := c.call(ctx, "GET", "/api/v3/diskspace", nil, nil, &ds); err != nil {
		return nil, err
	}
	var folders []struct {
		Path string `json:"path"`
	}
	if err := c.call(ctx, "GET", "/api/v3/rootfolder", nil, nil, &folders); err != nil {
		return nil, err
	}
	out := []Disk{}
	used := map[int]bool{}
	for _, f := range folders {
		// A folder is on the disk with the longest matching mount point.
		best, length := -1, -1
		for i, d := range ds {
			mount := strings.TrimRight(d.Path, "/")
			if d.Total > 0 && len(mount) > length && strings.HasPrefix(strings.TrimRight(f.Path, "/")+"/", mount+"/") {
				best, length = i, len(mount)
			}
		}
		if best < 0 || used[best] {
			continue
		}
		used[best] = true
		d := ds[best]
		label := d.Label
		if label == "" {
			label = d.Path
		}
		out = append(out, Disk{Label: label, FreeGB: d.Free / (1 << 30), TotalGB: d.Total / (1 << 30)})
	}
	return out, nil
}

// mergeDisks drops repeats: Sonarr and Radarr list the same disks.
func mergeDisks(lists ...[]Disk) []Disk {
	out := []Disk{}
	seen := map[string]bool{}
	for _, ds := range lists {
		for _, d := range ds {
			key := fmt.Sprintf("%.0f/%.0f", d.TotalGB, d.FreeGB)
			if !seen[key] {
				seen[key] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// Found is a search result.
type Found struct {
	// ExternalID is TheTVDB's id for a series, TMDB's for a film.
	ExternalID int64  `json:"external_id"`
	Title      string `json:"title"`
	Year       int    `json:"year"`
	Overview   string `json:"overview,omitempty"`
	Poster     string `json:"poster,omitempty"`
	InLibrary  bool   `json:"in_library"`
}

type lookup struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Year     int    `json:"year"`
	Overview string `json:"overview"`
	Poster   string `json:"remotePoster"`
	TvdbID   int64  `json:"tvdbId"`
	TmdbID   int64  `json:"tmdbId"`
}

func (c *client) lookupPath() string {
	if c.name == Sonarr {
		return "/api/v3/series/lookup"
	}
	return "/api/v3/movie/lookup"
}

func (c *client) search(ctx context.Context, term string) ([]Found, error) {
	var ls []lookup
	if err := c.call(ctx, "GET", c.lookupPath(), url.Values{"term": {term}}, nil, &ls); err != nil {
		return nil, err
	}
	out := []Found{}
	for _, l := range ls {
		if len(out) == 20 {
			break
		}
		f := Found{ExternalID: l.TmdbID, Title: l.Title, Year: l.Year, Overview: l.Overview, InLibrary: l.ID != 0}
		if c.name == Sonarr {
			f.ExternalID = l.TvdbID
		}
		if strings.HasPrefix(l.Poster, "https://") {
			f.Poster = l.Poster
		}
		if f.ExternalID != 0 {
			out = append(out, f)
		}
	}
	return out, nil
}

// Options are the choices when adding something.
type Options struct {
	Profiles []Profile `json:"profiles"`
	Folders  []string  `json:"folders"`
}

type Profile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (c *client) options(ctx context.Context) (*Options, error) {
	o := &Options{Profiles: []Profile{}, Folders: []string{}}
	if err := c.call(ctx, "GET", "/api/v3/qualityprofile", nil, nil, &o.Profiles); err != nil {
		return nil, err
	}
	var folders []struct {
		Path string `json:"path"`
	}
	if err := c.call(ctx, "GET", "/api/v3/rootfolder", nil, nil, &folders); err != nil {
		return nil, err
	}
	for _, f := range folders {
		o.Folders = append(o.Folders, f.Path)
	}
	return o, nil
}

// Add is a request to follow a series or get a film.
type Add struct {
	ExternalID int64  `json:"external_id"`
	ProfileID  int64  `json:"profile_id"`
	Folder     string `json:"folder"`
	// Monitor picks the episodes of a series: all, future or firstSeason.
	Monitor string `json:"monitor"`
}

// add looks the title up again, so that what is added comes from the app
// itself and not from the browser.
func (c *client) add(ctx context.Context, a Add) error {
	term, idField := fmt.Sprintf("tmdb:%d", a.ExternalID), "tmdbId"
	if c.name == Sonarr {
		term, idField = fmt.Sprintf("tvdb:%d", a.ExternalID), "tvdbId"
	}
	var found []map[string]any
	if err := c.call(ctx, "GET", c.lookupPath(), url.Values{"term": {term}}, nil, &found); err != nil {
		return err
	}
	var item map[string]any
	for _, f := range found {
		if id, _ := f[idField].(float64); int64(id) == a.ExternalID {
			item = f
			break
		}
	}
	if item == nil {
		return &Problem{Code: "rejected", Detail: "no longer found"}
	}
	item["qualityProfileId"] = a.ProfileID
	item["rootFolderPath"] = a.Folder
	item["monitored"] = true
	if c.name == Radarr {
		item["minimumAvailability"] = "released"
		item["addOptions"] = map[string]any{"searchForMovie": true}
		return c.call(ctx, "POST", "/api/v3/movie", nil, item, nil)
	}
	item["seasonFolder"] = true
	item["addOptions"] = map[string]any{"monitor": a.Monitor, "searchForMissingEpisodes": true}
	// Sonarr 3 wants a language profile; version 4 has none and ignores it.
	var languages []Profile
	if err := c.call(ctx, "GET", "/api/v3/languageprofile", nil, nil, &languages); err == nil && len(languages) > 0 {
		item["languageProfileId"] = languages[0].ID
	}
	return c.call(ctx, "POST", "/api/v3/series", nil, item, nil)
}

// searchNow makes the app look for one episode or film by itself.
func (c *client) searchNow(ctx context.Context, id int64) error {
	body := map[string]any{"name": "MoviesSearch", "movieIds": []int64{id}}
	if c.name == Sonarr {
		body = map[string]any{"name": "EpisodeSearch", "episodeIds": []int64{id}}
	}
	return c.call(ctx, "POST", "/api/v3/command", nil, body, nil)
}

// Release is one version on offer.
type Release struct {
	GUID      string   `json:"guid"`
	IndexerID int64    `json:"indexer_id"`
	Title     string   `json:"title"`
	Indexer   string   `json:"indexer"`
	Quality   string   `json:"quality"`
	SizeMB    float64  `json:"size_mb"`
	AgeDays   int      `json:"age_days"`
	Score     int      `json:"score"`
	Approved  bool     `json:"approved"`
	Reasons   []string `json:"reasons"`
}

// releases asks every indexer what there is, which takes a while.
func (c *client) releases(ctx context.Context, id int64) ([]Release, error) {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	param := "movieId"
	if c.name == Sonarr {
		param = "episodeId"
	}
	var rs []struct {
		GUID      string  `json:"guid"`
		IndexerID int64   `json:"indexerId"`
		Indexer   string  `json:"indexer"`
		Title     string  `json:"title"`
		Size      float64 `json:"size"`
		Age       int     `json:"age"`
		Score     int     `json:"customFormatScore"`
		Rejected  bool    `json:"rejected"`
		Quality   struct {
			Quality struct {
				Name string `json:"name"`
			} `json:"quality"`
		} `json:"quality"`
		Rejections []json.RawMessage `json:"rejections"`
	}
	if err := c.call(ctx, "GET", "/api/v3/release", url.Values{param: {strconv.FormatInt(id, 10)}}, nil, &rs); err != nil {
		return nil, err
	}
	out := []Release{}
	for _, r := range rs {
		rel := Release{GUID: r.GUID, IndexerID: r.IndexerID, Title: r.Title, Indexer: r.Indexer, Quality: r.Quality.Quality.Name,
			SizeMB: r.Size / (1 << 20), AgeDays: r.Age, Score: r.Score, Approved: !r.Rejected, Reasons: []string{}}
		for _, raw := range r.Rejections {
			// A plain text in most versions, an object in some.
			var s string
			var o struct {
				Reason string `json:"reason"`
			}
			if json.Unmarshal(raw, &s) == nil || (json.Unmarshal(raw, &o) == nil && o.Reason != "") {
				rel.Reasons = append(rel.Reasons, s+o.Reason)
			}
		}
		out = append(out, rel)
	}
	// The app's own ranking, with what it would refuse last.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Approved && !out[j].Approved })
	return out, nil
}

func (c *client) grab(ctx context.Context, guid string, indexerID int64) error {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	return c.call(ctx, "POST", "/api/v3/release", nil, map[string]any{"guid": guid, "indexerId": indexerID}, nil)
}
