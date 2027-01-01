package media

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

const watchedTable = `CREATE TABLE media_watched (viewed_at INTEGER NOT NULL, account_id INTEGER NOT NULL, rating_key TEXT NOT NULL, detail TEXT NOT NULL,
	PRIMARY KEY (viewed_at, account_id, rating_key))`

// fakeHistory is a Plex with n plays, one a minute, alternating between Anna
// (1) and Lise (2). Once failAfter pages are served, it breaks.
type fakeHistory struct{ n, failAfter, pages int }

func (f *fakeHistory) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/accounts" {
		_, _ = fmt.Fprint(w, `{"MediaContainer":{"Account":[{"id":1,"name":"Anna"},{"id":2,"name":"Lise"}]}}`)
		return
	}
	f.pages++
	if f.failAfter > 0 && f.pages > f.failAfter {
		w.WriteHeader(500)
		return
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
	size, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Size"))
	items := []string{}
	for i := f.n - start; i > 0 && len(items) < size; i-- {
		items = append(items, fmt.Sprintf(`{"ratingKey":"%d","type":"episode","title":"Part %d","grandparentTitle":"The Show","parentIndex":1,"index":%d,"viewedAt":%d,"accountID":%d}`,
			i, i, i, 1700000000+i*60, 1+i%2))
	}
	_, _ = fmt.Fprintf(w, `{"MediaContainer":{"Metadata":[%s]}}`, strings.Join(items, ","))
}

type watchedReply struct {
	Entries  []Watched
	People   []Person
	More     bool
	Problems map[string]*Problem
}

func TestWatched_CopiesHistoryOnce(t *testing.T) {
	db := testDB(t)
	if _, err := db.Exec(watchedTable); err != nil {
		t.Fatal(err)
	}
	plex := &fakeHistory{n: 1200, failAfter: 2}
	srv := httptest.NewServer(plex)
	defer srv.Close()
	setUp(t, db, Plex, srv.URL)
	count := func() (n int) {
		if err := db.QueryRow("SELECT COUNT(*) FROM media_watched").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Breaking off half-way must not hide the older part from the next try.
	if err := syncWatched(context.Background(), db); err == nil || count() != 0 {
		t.Fatalf("broken copy: err %v, %d saved", err, count())
	}
	plex.failAfter, plex.pages = 0, 0
	if err := syncWatched(context.Background(), db); err != nil || count() != 1200 {
		t.Fatalf("copy: err %v, %d saved", err, count())
	}
	plex.n, plex.pages = 1203, 0
	if err := syncWatched(context.Background(), db); err != nil || count() != 1203 || plex.pages > 2 {
		t.Fatalf("update: err %v, %d saved, %d pages read", err, count(), plex.pages)
	}
	var stored string
	if err := db.QueryRow("SELECT detail FROM media_watched LIMIT 1").Scan(&stored); err != nil || strings.Contains(stored, "Show") {
		t.Errorf("stored in the clear: %q %v", stored, err)
	}

	get := func(q string) (r watchedReply) {
		code, body := ask(t, db, "GET", "/media/watched"+q, "")
		if err := json.Unmarshal([]byte(body), &r); code != 200 || err != nil {
			t.Fatal(code, err, body)
		}
		return r
	}
	all := get("")
	if len(all.Entries) != 50 || !all.More || all.Entries[0].Detail != "S01E1203 · Part 1203" || all.Entries[0].Person != "Lise" {
		t.Errorf("first page: %d entries, more %v, first %+v", len(all.Entries), all.More, all.Entries[0])
	}
	if len(all.People) != 2 || all.People[0] != (Person{1, "Anna"}) {
		t.Errorf("people = %+v", all.People)
	}
	if last := get("?account=1&offset=600"); len(last.Entries) != 1 || last.More || last.Entries[0].Person != "Anna" {
		t.Errorf("Anna's last page: %+v", last)
	}

	// The copy stays readable when Plex is gone.
	srv.Close()
	if r := get(""); len(r.Entries) != 50 || r.Problems[Plex] == nil || r.Problems[Plex].Code != "unreachable" {
		t.Errorf("without Plex: %d entries, problems %v", len(r.Entries), r.Problems)
	}
	if code, _ := ask(t, db, "GET", "/media/watched?account=x", ""); code != 400 {
		t.Error("bad account accepted")
	}
}

func TestProgress(t *testing.T) {
	db := testDB(t)
	plex := newFakeApp(t, map[string]string{
		"GET /library/onDeck": `{"MediaContainer":{"Metadata":[
			{"type":"movie","title":"Film","year":2026,"duration":6000000,"viewOffset":3000000},
			{"type":"episode","title":"Two","grandparentTitle":"The Show","parentIndex":1,"index":2,"duration":1000}]}}`,
		"GET /library/sections": `{"MediaContainer":{"Directory":[{"key":"1","type":"movie"},{"key":"2","type":"show"}]}}`,
		"GET /library/sections/2/all": `{"MediaContainer":{"Metadata":[
			{"title":"Done","leafCount":5,"viewedLeafCount":5},{"title":"Untouched","leafCount":5},
			{"title":"Older","leafCount":20,"viewedLeafCount":12,"lastViewedAt":1},{"title":"Newer","leafCount":8,"viewedLeafCount":1,"lastViewedAt":2}]}}`,
	})
	setUp(t, db, Plex, plex.URL)
	_, body := ask(t, db, "GET", "/media/progress", "")
	var r struct {
		Next   []Next
		Series []Progress
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Next) != 2 || r.Next[0] != (Next{"movie", "Film", "2026", 50, 50}) || r.Next[1] != (Next{"episode", "The Show", "S01E02 · Two", 0, 0}) {
		t.Errorf("next = %+v", r.Next)
	}
	if len(r.Series) != 2 || r.Series[0] != (Progress{"Newer", 1, 8}) || r.Series[1] != (Progress{"Older", 12, 20}) {
		t.Errorf("series = %+v", r.Series)
	}
}
