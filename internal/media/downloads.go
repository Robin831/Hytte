package media

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// Download is one thing being fetched, with what SABnzbd knows about the
// transfer and what Sonarr or Radarr knows about the content.
type Download struct {
	// ID is SABnzbd's id; empty for something only Sonarr or Radarr lists.
	ID string `json:"id"`
	// Source and SourceID identify the entry in Sonarr or Radarr, if any.
	Source   string  `json:"source,omitempty"`
	SourceID int64   `json:"source_id,omitempty"`
	Title    string  `json:"title"`
	Detail   string  `json:"detail,omitempty"`
	Release  string  `json:"release,omitempty"`
	SizeMB   float64 `json:"size_mb"`
	LeftMB   float64 `json:"left_mb"`
	TimeLeft string  `json:"time_left,omitempty"`
	// State: downloading, queued, paused, unpacking, importing, waiting, failed.
	State    string `json:"state"`
	Priority string `json:"priority,omitempty"`
	// Problem is what the apps say is wrong, in their own words.
	Problem string `json:"problem,omitempty"`
}

// Downloads is everything in the queue right now.
type Downloads struct {
	Paused    bool                `json:"paused"`
	SpeedKBps float64             `json:"speed_kbps"`
	TimeLeft  string              `json:"time_left,omitempty"`
	LeftMB    float64             `json:"left_mb"`
	Items     []Download          `json:"items"`
	Failed    []Download          `json:"failed"`
	Problems  map[string]*Problem `json:"problems"`

	disks []Disk
}

// number reads SABnzbd's numbers, which come as strings.
type number float64

func (n *number) UnmarshalJSON(b []byte) error {
	f, err := strconv.ParseFloat(strings.Trim(string(b), `" `), 64)
	if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		*n = number(f)
	}
	return nil
}

type sabQueue struct {
	Version   string `json:"version"`
	Paused    bool   `json:"paused"`
	KBPerSec  number `json:"kbpersec"`
	TimeLeft  string `json:"timeleft"`
	MBLeft    number `json:"mbleft"`
	DiskFree  number `json:"diskspace2"`
	DiskTotal number `json:"diskspacetotal2"`
	Slots     []struct {
		ID       string `json:"nzo_id"`
		Filename string `json:"filename"`
		Status   string `json:"status"`
		MB       number `json:"mb"`
		MBLeft   number `json:"mbleft"`
		TimeLeft string `json:"timeleft"`
		Priority string `json:"priority"`
	} `json:"slots"`
}

type sabHistory struct {
	Slots []struct {
		ID      string `json:"nzo_id"`
		Name    string `json:"name"`
		Status  string `json:"status"`
		Message string `json:"fail_message"`
		Bytes   number `json:"bytes"`
	} `json:"slots"`
}

// sab runs one SABnzbd command. SABnzbd reports failures as a normal reply.
func (c *client) sab(ctx context.Context, params url.Values, out any) error {
	var raw json.RawMessage
	if err := c.call(ctx, "GET", "/api", params, nil, &raw); err != nil {
		return err
	}
	var reply struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &reply) == nil && (reply.Error != "" || (reply.Status != nil && !*reply.Status)) {
		if strings.Contains(strings.ToLower(reply.Error), "api key") {
			return &Problem{Code: "wrong_key"}
		}
		return &Problem{Code: "rejected", Detail: reply.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Problem{Code: "unexpected", Detail: "the answer was not understood"}
	}
	return nil
}

func (c *client) sabQueue(ctx context.Context) (*sabQueue, error) {
	var r struct {
		Queue *sabQueue `json:"queue"`
	}
	if err := c.sab(ctx, url.Values{"mode": {"queue"}, "limit": {"200"}}, &r); err != nil {
		return nil, err
	}
	if r.Queue == nil {
		return nil, &Problem{Code: "not_found"}
	}
	return r.Queue, nil
}

func (c *client) sabHistory(ctx context.Context) (*sabHistory, error) {
	var r struct {
		History sabHistory `json:"history"`
	}
	err := c.sab(ctx, url.Values{"mode": {"history"}, "limit": {"60"}}, &r)
	return &r.History, err
}

type arrQueueItem struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	State    string `json:"trackedDownloadState"`
	Health   string `json:"trackedDownloadStatus"`
	Error    string `json:"errorMessage"`
	Messages []struct {
		Title    string   `json:"title"`
		Messages []string `json:"messages"`
	} `json:"statusMessages"`
	DownloadID string   `json:"downloadId"`
	Size       float64  `json:"size"`
	SizeLeft   float64  `json:"sizeleft"`
	TimeLeft   string   `json:"timeleft"`
	Series     *series  `json:"series"`
	Episode    *episode `json:"episode"`
	Movie      *movie   `json:"movie"`
}

func (c *client) arrQueue(ctx context.Context) ([]arrQueueItem, error) {
	q := url.Values{"page": {"1"}, "pageSize": {"200"}}
	if c.name == Sonarr {
		q.Set("includeSeries", "true")
		q.Set("includeEpisode", "true")
		q.Set("includeUnknownSeriesItems", "true")
	} else {
		q.Set("includeMovie", "true")
		q.Set("includeUnknownMovieItems", "true")
	}
	var r struct {
		Records []arrQueueItem `json:"records"`
	}
	err := c.call(ctx, "GET", "/api/v3/queue", q, nil, &r)
	return r.Records, err
}

func (it *arrQueueItem) problem() string {
	if it.Health == "ok" && it.Error == "" {
		return ""
	}
	parts := []string{}
	if it.Error != "" {
		parts = append(parts, it.Error)
	}
	for _, m := range it.Messages {
		parts = append(parts, m.Messages...)
	}
	return strings.Join(unique(parts), " · ")
}

func unique(in []string) []string {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// mergeDownloads joins the three apps' views. A season pack is one download
// that Sonarr lists once per episode.
func mergeDownloads(q *sabQueue, h *sabHistory, arr map[string][]arrQueueItem) *Downloads {
	d := &Downloads{Items: []Download{}, Failed: []Download{}, Problems: map[string]*Problem{}}

	type entry struct {
		Download
		episodes int
		used     bool
	}
	known := map[string]*entry{}
	order := []*entry{}
	for _, source := range []string{Sonarr, Radarr} {
		for i := range arr[source] {
			it := &arr[source][i]
			if e := known[it.DownloadID]; e != nil && it.DownloadID != "" {
				e.episodes++
				if it.Episode != nil {
					e.Detail = fmt.Sprintf("S%02d · %d ep", it.Episode.Season, e.episodes)
				}
				continue
			}
			e := &entry{episodes: 1, Download: Download{
				Source: source, SourceID: it.ID, Title: it.Title, Release: it.Title, Problem: it.problem(),
				SizeMB: it.Size / (1 << 20), LeftMB: it.SizeLeft / (1 << 20), TimeLeft: it.TimeLeft, State: arrState(it),
			}}
			switch {
			case it.Series != nil && it.Series.Title != "":
				e.Title = it.Series.Title
				if it.Episode != nil {
					e.Detail = it.Episode.label()
				}
			case it.Movie != nil && it.Movie.Title != "":
				e.Title, e.Detail = it.Movie.Title, it.Movie.year()
			}
			if it.DownloadID != "" {
				known[it.DownloadID] = e
			}
			order = append(order, e)
		}
	}
	// named fills in what SABnzbd can't know: what the download contains.
	named := func(id, name string) Download {
		if e := known[id]; e != nil {
			e.used = true
			out := e.Download
			out.ID = id
			return out
		}
		return Download{ID: id, Title: name}
	}

	if q != nil {
		d.Paused, d.SpeedKBps, d.LeftMB = q.Paused, float64(q.KBPerSec), float64(q.MBLeft)
		if d.SpeedKBps > 0 {
			d.TimeLeft = q.TimeLeft
		}
		if q.DiskTotal > 0 {
			d.disks = []Disk{{Label: "SABnzbd", FreeGB: float64(q.DiskFree), TotalGB: float64(q.DiskTotal)}}
		}
		for _, s := range q.Slots {
			it := named(s.ID, s.Filename)
			it.SizeMB, it.LeftMB, it.TimeLeft, it.Release = float64(s.MB), float64(s.MBLeft), "", s.Filename
			it.Priority = strings.ToLower(s.Priority)
			switch s.Status {
			case "Paused":
				it.State = "paused"
			case "Downloading":
				it.State, it.TimeLeft = "downloading", s.TimeLeft
			default:
				it.State = "queued"
			}
			if d.Paused && it.State == "downloading" {
				it.State = "queued"
			}
			d.Items = append(d.Items, it)
		}
	}
	if h != nil {
		for _, s := range h.Slots {
			switch s.Status {
			case "Completed":
				continue // still listed below while it waits to be imported
			case "Failed":
				it := named(s.ID, s.Name)
				it.State, it.Release, it.SizeMB = "failed", s.Name, float64(s.Bytes)/(1<<20)
				if s.Message != "" {
					it.Problem = s.Message
				}
				d.Failed = append(d.Failed, it)
			default:
				it := named(s.ID, s.Name)
				it.State, it.Release, it.SizeMB, it.LeftMB = "unpacking", s.Name, float64(s.Bytes)/(1<<20), 0
				d.Items = append(d.Items, it)
			}
		}
	}
	for _, e := range order {
		if !e.used {
			d.Items = append(d.Items, e.Download)
		}
	}
	return d
}

func arrState(it *arrQueueItem) string {
	switch it.State {
	case "importPending", "importBlocked":
		return "waiting"
	case "importing", "imported":
		return "importing"
	case "failed", "failedPending":
		return "failed"
	}
	switch it.Status {
	case "paused", "downloading", "failed":
		return it.Status
	case "completed":
		return "waiting"
	}
	return "queued"
}
