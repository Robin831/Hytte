package media

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Robin831/Hytte/internal/encryption"
	"github.com/go-chi/chi/v5"
	_ "modernc.org/sqlite"
)

const secret = "s3cret-key"

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "media-tests")
	t.Setenv("HEALTHCHECK_ALLOWED_HOSTS", "127.0.0.1")
	encryption.ResetEncryptionKey()
	t.Cleanup(encryption.ResetEncryptionKey)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("CREATE TABLE media_settings (name TEXT PRIMARY KEY, config TEXT NOT NULL, updated_at TEXT NOT NULL DEFAULT '')"); err != nil {
		t.Fatal(err)
	}
	return db
}

// fakeApp answers by "METHOD /path" (SABnzbd: "mode" or "mode/name") and
// records what it was asked.
type fakeApp struct {
	*httptest.Server
	mu     sync.Mutex // the page asks several things at once
	asked  []string
	bodies []string
}

func newFakeApp(t *testing.T, replies map[string]string) *fakeApp {
	t.Helper()
	f := &fakeApp{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		q := r.URL.Query()
		if m := q.Get("mode"); m != "" {
			key = strings.TrimSuffix(m+"/"+q.Get("name"), "/")
		}
		q.Del("apikey")
		q.Del("output")
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.asked = append(f.asked, key+"?"+q.Encode())
		f.bodies = append(f.bodies, string(body))
		f.mu.Unlock()
		if r.Header.Get("X-Api-Key")+r.URL.Query().Get("apikey")+r.Header.Get("X-Plex-Token") != secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply, ok := replies[key]
		if !ok {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<html>nothing here</html>")
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(f.Close)
	return f
}

func setUp(t *testing.T, db *sql.DB, name, url string) {
	t.Helper()
	if err := save(context.Background(), db, name, Service{URL: url, Key: secret}); err != nil {
		t.Fatal(err)
	}
}

func ask(t *testing.T, db *sql.DB, method, path, body string) (int, string) {
	t.Helper()
	r := chi.NewRouter()
	RegisterRoutes(r, db)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w.Code, w.Body.String()
}

func TestCleanURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://sonarr.box.example/":                       "https://sonarr.box.example",
		"sonarr.box.example":                                "https://sonarr.box.example",
		" https://box.example/sonarr/settings/general?x#y ": "https://box.example/sonarr",
		"http://box.example:8080/sabnzbd/":                  "http://box.example:8080/sabnzbd",
		"https://box.example/web/index.html":                "https://box.example",
		"https://user:pw@box.example/radarr":                "https://box.example/radarr",
		"ftp://box.example":                                 "",
		"":                                                  "",
	} {
		if got, err := cleanURL(in); got != want || (want == "") != (err != nil) {
			t.Errorf("cleanURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestSettings_NeverReturnSecretsAndKeepBlankOnes(t *testing.T) {
	db := testDB(t)
	if code, body := ask(t, db, "PUT", "/media/settings/sonarr", `{"url":"https://a.example/","key":"`+secret+`"}`); code != 204 {
		t.Fatal(code, body)
	}
	if code, _ := ask(t, db, "PUT", "/media/settings/login", `{"username":"robin","password":"front-pw"}`); code != 204 {
		t.Fatal(code)
	}
	_, body := ask(t, db, "GET", "/media/settings", "")
	if strings.Contains(body, secret) || strings.Contains(body, "front-pw") || !strings.Contains(body, `"has_key":true`) {
		t.Errorf("settings = %s", body)
	}
	var stored string
	if err := db.QueryRow("SELECT group_concat(config) FROM media_settings").Scan(&stored); err != nil || strings.Contains(stored, secret) || strings.Contains(stored, "front-pw") {
		t.Errorf("stored in the clear: %s (%v)", stored, err)
	}

	// A new path on the same server keeps the key; another server must not get it.
	if code, _ := ask(t, db, "PUT", "/media/settings/sonarr", `{"url":"https://a.example/sonarr"}`); code != 204 {
		t.Error("blank key not kept:", code)
	}
	if code, _ := ask(t, db, "PUT", "/media/settings/sonarr", `{"url":"https://evil.example"}`); code != 400 {
		t.Error("saved key moved to another server:", code)
	}
	var s Service
	if err := load(context.Background(), db, Sonarr, &s); err != nil || s != (Service{"https://a.example/sonarr", secret}) {
		t.Errorf("saved %+v, %v", s, err)
	}
	if code, _ := ask(t, db, "PUT", "/media/settings/login2", `{"url":"https://a.example","key":"x"}`); code != 400 {
		t.Error("unknown app accepted")
	}
}

func TestConnection_ExplainsWhatIsWrong(t *testing.T) {
	db := testDB(t)
	page := func(status int, kind, body string, header ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", kind)
			if len(header) == 2 {
				w.Header().Set(header[0], header[1])
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}
	}
	status := `{"appName":"Sonarr","version":"4.0.9"}`
	for name, c := range map[string]struct {
		app    string
		answer http.HandlerFunc
		want   string
	}{
		"works":             {Sonarr, page(200, "application/json", status), ""},
		"other app":         {Radarr, page(200, "application/json", status), "rejected"},
		"wrong key":         {Sonarr, page(401, "application/json", `{"error":"Unauthorized"}`), "wrong_key"},
		"sab wrong key":     {Sabnzbd, page(200, "application/json", `{"status":false,"error":"API Key Incorrect"}`), "wrong_key"},
		"sab host":          {Sabnzbd, page(403, "text/plain", "Access denied - Hostname verification failed"), "rejected"},
		"login in front":    {Sonarr, page(401, "text/html", "<html>", "WWW-Authenticate", `Basic realm="box"`), "front_login"},
		"login page":        {Sonarr, page(200, "text/html", `<html><input type="password"></html>`), "login_page"},
		"sent to a login":   {Sonarr, page(302, "text/html", "", "Location", "/login?r=x"), "login_page"},
		"moved":             {Sonarr, page(301, "text/html", "", "Location", "https://new.example/"), "moved"},
		"some other page":   {Sonarr, page(200, "text/html", "<html>Welcome</html>"), "not_found"},
		"nothing there":     {Sonarr, page(404, "text/html", "<html>404</html>"), "not_found"},
		"unexpected answer": {Sonarr, page(200, "application/json", `[1`), "unexpected"},
	} {
		srv := httptest.NewServer(c.answer)
		setUp(t, db, c.app, srv.URL)
		_, body := ask(t, db, "POST", "/media/settings/"+c.app+"/test", "")
		srv.Close()
		var got struct {
			OK      bool
			Problem *Problem
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		code := ""
		if got.Problem != nil {
			code = got.Problem.Code
		}
		if code != c.want || got.OK != (c.want == "") {
			t.Errorf("%s: %s, want %q", name, body, c.want)
		}
	}

	// A server that is gone. SABnzbd's key is part of the address, which the
	// network error would repeat.
	srv := httptest.NewServer(nil)
	srv.Close()
	setUp(t, db, Sabnzbd, srv.URL)
	if _, body := ask(t, db, "POST", "/media/settings/sabnzbd/test", ""); !strings.Contains(body, "unreachable") || strings.Contains(body, secret) {
		t.Errorf("gone server: %s", body)
	}
	// Hytte's own machine stays out of reach.
	t.Setenv("HEALTHCHECK_ALLOWED_HOSTS", "")
	if _, body := ask(t, db, "POST", "/media/settings/sabnzbd/test", ""); !strings.Contains(body, "blocked") {
		t.Errorf("internal address reached: %s", body)
	}
}

func TestLoginInFront_SentOnlyWhenAskedFor(t *testing.T) {
	db := testDB(t)
	var unasked bool
	guarded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "robin" || p != "pw" {
			w.Header().Set("WWW-Authenticate", `Basic realm="box"`)
			w.WriteHeader(401)
			return
		}
		if r.Header.Get("X-Api-Key") != secret {
			t.Error("the app's own key is missing behind the login")
		}
		_, _ = io.WriteString(w, `{"appName":"Sonarr","version":"4"}`)
	}))
	defer guarded.Close()
	open := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _, unasked = r.BasicAuth()
		_, _ = io.WriteString(w, `{"appName":"Radarr","version":"5"}`)
	}))
	defer open.Close()
	setUp(t, db, Sonarr, guarded.URL)
	setUp(t, db, Radarr, open.URL)

	if _, body := ask(t, db, "POST", "/media/settings/sonarr/test", ""); !strings.Contains(body, "front_login") {
		t.Errorf("without a login: %s", body)
	}
	if err := save(context.Background(), db, login, Login{"robin", "pw"}); err != nil {
		t.Fatal(err)
	}
	if _, body := ask(t, db, "POST", "/media/settings/sonarr/test", ""); !strings.Contains(body, `"ok":true`) {
		t.Errorf("with the login: %s", body)
	}
	if _, body := ask(t, db, "POST", "/media/settings/radarr/test", ""); !strings.Contains(body, `"ok":true`) || unasked {
		t.Errorf("login sent unasked: %v, %s", unasked, body)
	}
}

const sabQueueReply = `{"queue":{"version":"4.5.1","paused":false,"kbpersec":"51200.00","timeleft":"0:10:00","mbleft":"900.00","mb":"3000",
 "diskspace2":"120.5","diskspacetotal2":"2000",
 "slots":[
  {"nzo_id":"SABnzbd_nzo_a","filename":"Show.S02.pack","status":"Downloading","mb":"2000.0","mbleft":"500.0","timeleft":"0:05:00","priority":"High"},
  {"nzo_id":"SABnzbd_nzo_b","filename":"Some.Film.2026","status":"Queued","mb":"400","mbleft":"400","timeleft":"0:09:00","priority":"Normal"},
  {"nzo_id":"SABnzbd_nzo_c","filename":"linux.iso","status":"Paused","mb":"1","mbleft":"1","timeleft":"0:00:00","priority":"Low"}]}}`

const sabHistoryReply = `{"history":{"slots":[
  {"nzo_id":"SABnzbd_nzo_d","name":"Done.Film","status":"Completed","bytes":1048576},
  {"nzo_id":"SABnzbd_nzo_e","name":"Bad.Film","status":"Failed","fail_message":"Unpacking failed","bytes":2097152},
  {"nzo_id":"SABnzbd_nzo_f","name":"Busy.Film","status":"Extracting","bytes":1048576}]}}`

func TestDownloads_JoinsTheApps(t *testing.T) {
	db := testDB(t)
	sab := newFakeApp(t, map[string]string{"queue": sabQueueReply, "history": sabHistoryReply})
	show := func(id, ep int) string {
		return fmt.Sprintf(`{"id":%d,"title":"Show.S02.pack","downloadId":"SABnzbd_nzo_a","status":"downloading","trackedDownloadStatus":"ok",
			"series":{"title":"The Show"},"episode":{"seasonNumber":2,"episodeNumber":%d,"title":"One"}}`, id, ep)
	}
	sonarr := newFakeApp(t, map[string]string{"GET /api/v3/queue": `{"records":[` + show(11, 1) + `,` + show(12, 2) + `]}`})
	radarr := newFakeApp(t, map[string]string{"GET /api/v3/queue": `{"records":[
		{"id":5,"title":"Some.Film.2026","downloadId":"SABnzbd_nzo_b","status":"queued","trackedDownloadStatus":"ok","movie":{"title":"Some Film","year":2026}},
		{"id":6,"title":"Done.Film","downloadId":"SABnzbd_nzo_d","status":"completed","trackedDownloadState":"importBlocked","trackedDownloadStatus":"warning",
		 "statusMessages":[{"title":"x","messages":["Not an upgrade","Not an upgrade"]}],"movie":{"title":"Done Film","year":2025}}]}`})
	setUp(t, db, Sabnzbd, sab.URL)
	setUp(t, db, Sonarr, sonarr.URL)
	setUp(t, db, Radarr, radarr.URL)

	code, body := ask(t, db, "GET", "/media/downloads", "")
	var d Downloads
	if err := json.Unmarshal([]byte(body), &d); code != 200 || err != nil {
		t.Fatal(code, err, body)
	}
	if d.SpeedKBps != 51200 || d.TimeLeft != "0:10:00" || len(d.Problems) != 1 {
		t.Errorf("summary: %+v", d)
	}
	got := []string{}
	for _, it := range append(d.Items, d.Failed...) {
		got = append(got, strings.Join([]string{it.ID, it.Title, it.Detail, it.State, it.Priority, it.Problem, fmt.Sprint(it.SourceID)}, "|"))
	}
	want := []string{
		"SABnzbd_nzo_a|The Show|S02 · 2 ep|downloading|high||11",
		"SABnzbd_nzo_b|Some Film|2026|queued|normal||5",
		"SABnzbd_nzo_c|linux.iso||paused|low||0",
		"SABnzbd_nzo_f|Busy.Film||unpacking|||0",
		"|Done Film|2025|waiting||Not an upgrade|6",
		"SABnzbd_nzo_e|Bad.Film||failed||Unpacking failed|0",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDownloads_OneAppDownDoesNotHideTheOthers(t *testing.T) {
	db := testDB(t)
	sab := newFakeApp(t, map[string]string{"queue": sabQueueReply, "history": sabHistoryReply})
	setUp(t, db, Sabnzbd, sab.URL)
	setUp(t, db, Sonarr, sab.URL+"/wrong")
	_, body := ask(t, db, "GET", "/media/downloads", "")
	var d Downloads
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if d.Problems[Plex] == nil || d.Problems[Plex].Code != "not_configured" {
		t.Error("the page can't tell whether Plex is set up")
	}
	if len(d.Items) != 4 || d.Problems[Sonarr] == nil || d.Problems[Radarr].Code != "not_configured" || d.Problems[Sabnzbd] != nil {
		t.Errorf("%s", body)
	}
}

func TestDownloadActions(t *testing.T) {
	db := testDB(t)
	yes := `{"status":true}`
	sab := newFakeApp(t, map[string]string{"pause": yes, "resume": yes, "queue/pause": yes, "queue/delete": `{"status":false,"nzo_ids":[]}`,
		"queue/priority": `{"position":0}`, "switch": `{"result":{"position":0}}`, "retry": yes, "history/delete": yes})
	sonarr := newFakeApp(t, map[string]string{"DELETE /api/v3/queue/11": "{}"})
	setUp(t, db, Sabnzbd, sab.URL)
	setUp(t, db, Sonarr, sonarr.URL)

	id := `"id":"SABnzbd_nzo_a"`
	for _, c := range []struct {
		body string
		code int
		want string // the request it led to
	}{
		{`{"action":"pause_all"}`, 204, "pause?mode=pause"},
		{`{"action":"pause",` + id + `}`, 204, "queue/pause?mode=queue&name=pause&value=SABnzbd_nzo_a"},
		{`{"action":"top",` + id + `}`, 204, "switch?mode=switch&value=SABnzbd_nzo_a&value2=0"},
		{`{"action":"priority","priority":"high",` + id + `}`, 204, "queue/priority?mode=queue&name=priority&value=SABnzbd_nzo_a&value2=1"},
		{`{"action":"retry",` + id + `}`, 204, "retry?mode=retry&value=SABnzbd_nzo_a"},
		{`{"action":"remove_failed",` + id + `}`, 204, "history/delete?del_files=1&mode=history&name=delete&value=SABnzbd_nzo_a"},
		{`{"action":"remove",` + id + `}`, 502, "queue/delete?del_files=1&mode=queue&name=delete&value=SABnzbd_nzo_a"}, // already gone
		{`{"action":"remove","source":"sonarr","source_id":11,"another":true,` + id + `}`, 204, "DELETE /api/v3/queue/11?blocklist=true&removeFromClient=true&skipRedownload=false"},
		{`{"action":"remove","source":"sonarr","source_id":11}`, 204, "DELETE /api/v3/queue/11?blocklist=false&removeFromClient=true&skipRedownload=true"},
		// Nothing that reaches beyond one known download.
		{`{"action":"remove","id":"all"}`, 400, ""},
		{`{"action":"remove_failed","id":"failed"}`, 400, ""},
		{`{"action":"remove","id":"SABnzbd_nzo_a,SABnzbd_nzo_b"}`, 400, ""},
		{`{"action":"shutdown",` + id + `}`, 400, ""},
		{`{"action":"priority","priority":"-100",` + id + `}`, 400, ""},
	} {
		sab.asked, sonarr.asked = nil, nil
		code, reply := ask(t, db, "POST", "/media/downloads", c.body)
		if got := strings.Join(append(sab.asked, sonarr.asked...), ","); code != c.code || got != c.want {
			t.Errorf("%s: %d %s, asked %q, want %d %q", c.body, code, reply, got, c.code, c.want)
		}
	}
}

func TestOverview(t *testing.T) {
	db := testDB(t)
	soon := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	later := time.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	disk := `[{"path":"/","freeSpace":1,"totalSpace":1073741824},{"path":"/home/hd2","freeSpace":5,"totalSpace":1073741824},
		{"path":"/home/hd21","freeSpace":107374182400,"totalSpace":1073741824000},{"path":"/home/hd22","freeSpace":9,"totalSpace":1073741824}]`
	sonarr := newFakeApp(t, map[string]string{"GET /api/v3/diskspace": disk, "GET /api/v3/rootfolder": `[{"path":"/home/hd21/me/tv"},{"path":"/home/hd21/me/film/"}]`,
		"GET /api/v3/calendar": `[{"id":3,"title":"Two","seasonNumber":1,"episodeNumber":2,"airDateUtc":"` + later + `","series":{"title":"The Show"}}]`})
	radarr := newFakeApp(t, map[string]string{"GET /api/v3/diskspace": disk, "GET /api/v3/rootfolder": `[{"path":"/home/hd21/me/tv"},{"path":"/home/hd21/me/film/"}]`,
		"GET /api/v3/calendar": `[{"id":4,"title":"Film","year":2026,"inCinemas":"2026-01-01T00:00:00Z","digitalRelease":"` + soon + `"}]`})
	plex := newFakeApp(t, map[string]string{"GET /status/sessions": `{"MediaContainer":{"size":1,"Metadata":[{"type":"episode","title":"Pilot",
		"grandparentTitle":"Old Show","parentIndex":1,"index":1,"duration":1000,"viewOffset":250,"User":{"title":"Anna"},
		"Player":{"title":"TV","state":"paused"},"TranscodeSession":{"videoDecision":"transcode"}}]}}`})
	setUp(t, db, Sonarr, sonarr.URL)
	setUp(t, db, Radarr, radarr.URL)
	setUp(t, db, Plex, plex.URL)
	_, body := ask(t, db, "GET", "/media/overview", "")
	var o struct {
		Upcoming []Title
		Disks    []Disk
		Playing  []Playing
	}
	if err := json.Unmarshal([]byte(body), &o); err != nil {
		t.Fatal(err)
	}
	if len(o.Upcoming) != 2 || o.Upcoming[0].Title != "Film" || o.Upcoming[0].Release != "digital" || o.Upcoming[1].Detail != "S01E02 · Two" {
		t.Errorf("upcoming = %+v", o.Upcoming)
	}
	if len(o.Disks) != 1 || o.Disks[0].FreeGB != 100 || o.Disks[0].Label != "/home/hd21" {
		t.Errorf("disks = %+v, want only the library's disk, once", o.Disks)
	}
	if len(o.Playing) != 1 || o.Playing[0] != (Playing{"Old Show", "S01E01 · Pilot", "Anna", "TV", true, 25, true}) {
		t.Errorf("playing = %+v", o.Playing)
	}
}

func TestSearchAndAdd(t *testing.T) {
	db := testDB(t)
	sonarr := newFakeApp(t, map[string]string{
		"GET /api/v3/series/lookup":   `[{"title":"The Show","year":2020,"tvdbId":77,"titleSlug":"the-show","remotePoster":"https://img.example/p.jpg"},{"id":9,"title":"Had it","tvdbId":78}]`,
		"GET /api/v3/qualityprofile":  `[{"id":4,"name":"HD-1080p"}]`,
		"GET /api/v3/rootfolder":      `[{"path":"/tv"}]`,
		"GET /api/v3/languageprofile": `[{"id":1,"name":"English"}]`,
		"POST /api/v3/series":         `{"id":10}`,
	})
	setUp(t, db, Sonarr, sonarr.URL)
	_, body := ask(t, db, "GET", "/media/search?kind=series&q=show", "")
	if !strings.Contains(body, `"external_id":77`) || !strings.Contains(body, `"in_library":true`) {
		t.Errorf("search = %s", body)
	}
	if _, body = ask(t, db, "GET", "/media/options?kind=series", ""); !strings.Contains(body, "HD-1080p") || !strings.Contains(body, "/tv") {
		t.Errorf("options = %s", body)
	}
	if code, body := ask(t, db, "POST", "/media/add", `{"kind":"series","external_id":77,"profile_id":4,"folder":"/tv","monitor":"future"}`); code != 200 {
		t.Fatal(code, body)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(sonarr.bodies[len(sonarr.bodies)-1]), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["titleSlug"] != "the-show" || sent["qualityProfileId"] != 4.0 || sent["languageProfileId"] != 1.0 || sent["addOptions"].(map[string]any)["monitor"] != "future" {
		t.Errorf("added %v", sent)
	}
	if code, _ := ask(t, db, "POST", "/media/add", `{"kind":"series","external_id":5,"profile_id":4,"folder":"/tv"}`); code != 502 {
		t.Error("added something the app does not know:", code)
	}
	if code, body := ask(t, db, "GET", "/media/search?kind=movie&q=x", ""); code != 502 || !strings.Contains(body, "not_configured") {
		t.Errorf("film search without Radarr: %d %s", code, body)
	}
}

func TestReleases(t *testing.T) {
	db := testDB(t)
	radarr := newFakeApp(t, map[string]string{
		"GET /api/v3/release": `[{"guid":"g1","indexerId":2,"title":"Film.CAM","size":1048576,"rejected":true,"rejections":["Cam is not wanted"]},
			{"guid":"g2","indexerId":2,"title":"Film.1080p","size":2097152,"age":3,"quality":{"quality":{"name":"Bluray-1080p"}},"rejections":[]},
			{"guid":"g3","indexerId":2,"title":"Film.old","rejected":true,"rejections":[{"reason":"Too old"}]}]`,
		"POST /api/v3/release": `{}`, "POST /api/v3/command": `{}`,
	})
	setUp(t, db, Radarr, radarr.URL)
	_, body := ask(t, db, "GET", "/media/releases?kind=movie&id=4", "")
	var r struct{ Releases []Release }
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Releases) != 3 || r.Releases[0].GUID != "g2" || r.Releases[0].Quality != "Bluray-1080p" || r.Releases[2].Reasons[0] != "Too old" {
		t.Errorf("releases = %+v", r.Releases)
	}
	if code, _ := ask(t, db, "POST", "/media/releases", `{"kind":"movie","guid":"g2","indexer_id":2}`); code != 200 || radarr.bodies[1] != `{"guid":"g2","indexerId":2}` {
		t.Errorf("grab: %d %v", code, radarr.bodies)
	}
	if code, _ := ask(t, db, "POST", "/media/missing/search", `{"kind":"movie","id":4}`); code != 200 || radarr.bodies[2] != `{"movieIds":[4],"name":"MoviesSearch"}` {
		t.Errorf("search now: %d %v", code, radarr.bodies)
	}
}

func TestMissing(t *testing.T) {
	db := testDB(t)
	sonarr := newFakeApp(t, map[string]string{"GET /api/v3/wanted/missing": `{"totalRecords":120,"records":[
		{"id":1,"title":"Old","seasonNumber":1,"episodeNumber":1,"airDateUtc":"2020-01-01T00:00:00Z","series":{"title":"A"}},
		{"id":2,"title":"New","seasonNumber":1,"episodeNumber":2,"airDateUtc":"2026-01-01T00:00:00Z","series":{"title":"A"}}]}`})
	setUp(t, db, Sonarr, sonarr.URL)
	_, body := ask(t, db, "GET", "/media/missing", "")
	if !strings.Contains(body, `"episode_count":120`) || strings.Index(body, "New") > strings.Index(body, "Old") || !strings.Contains(body, `"movies":[]`) {
		t.Errorf("missing = %s", body)
	}
}

func TestPlexSignIn(t *testing.T) {
	db := testDB(t)
	approved := false
	var server *fakeApp
	tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Client-Identifier") == "" {
			t.Error("Plex needs to know who asks")
		}
		switch {
		case r.Method == "POST":
			_, _ = io.WriteString(w, `{"id":42,"code":"abcd"}`)
		case r.URL.Path == "/api/v2/pins/42" && approved:
			_, _ = io.WriteString(w, `{"authToken":"account-token"}`)
		case r.URL.Path == "/api/v2/pins/42":
			_, _ = io.WriteString(w, `{"authToken":null}`)
		default:
			_, _ = io.WriteString(w, `[{"provides":"server","owned":false,"accessToken":"friend","connections":[{"uri":"https://friend.example"}]},
				{"provides":"server","owned":true,"accessToken":"`+secret+`","connections":[{"uri":"https://10.0.0.1:1","local":true},{"uri":"`+server.URL+`"}]}]`)
		}
	}))
	defer tv.Close()
	server = &fakeApp{Server: httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"MediaContainer":{"friendlyName":"Box","version":"1.41.0-abc"}}`)
	}))}
	defer server.Close()
	oldTV, oldTLS := plexTV, httpClient.Transport.(*http.Transport).TLSClientConfig
	plexTV = tv.URL
	httpClient.Transport.(*http.Transport).TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
	defer func() { plexTV, httpClient.Transport.(*http.Transport).TLSClientConfig = oldTV, oldTLS }()

	if _, body := ask(t, db, "POST", "/media/plex/sign-in", ""); !strings.Contains(body, `"id":42`) || !strings.Contains(body, "app.plex.tv/auth#?") {
		t.Errorf("start = %s", body)
	}
	if _, body := ask(t, db, "POST", "/media/plex/sign-in/42", ""); !strings.Contains(body, `"done":false`) {
		t.Errorf("before approval = %s", body)
	}
	approved = true
	if _, body := ask(t, db, "POST", "/media/plex/sign-in/42", ""); !strings.Contains(body, `"done":true`) {
		t.Errorf("after approval = %s", body)
	}
	var s Service
	if err := load(context.Background(), db, Plex, &s); err != nil || s != (Service{server.URL, secret}) {
		t.Errorf("saved %+v, %v; want the own server with its key", s, err)
	}
}
