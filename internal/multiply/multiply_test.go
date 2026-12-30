package multiply

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/Robin831/Hytte/internal/db"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Init(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	t.Cleanup(func() { d.Close() })
	if _, err := d.Exec(`INSERT INTO users (id, email, name, google_id) VALUES (1, 'r@example.com', 'R', 'r')`); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRecordWorksOutTheProduct(t *testing.T) {
	d := setupTestDB(t)
	ctx := context.Background()
	// The client's own verdict is ignored, both ways.
	a, err := Record(ctx, d, 1, Attempt{Level: 4, Technique: "squares", A: 47, B: 53, Answer: 2491, Slip: "ones"})
	if err != nil || !a.Correct || a.Slip != "" {
		t.Fatalf("right answer = %+v, %v", a, err)
	}
	a, err = Record(ctx, d, 1, Attempt{Level: 4, Technique: "squares", A: 47, B: 53, Answer: 2509, Slip: "sign", Correct: true})
	if err != nil || a.Correct || a.Slip != "sign" {
		t.Fatalf("wrong answer = %+v, %v", a, err)
	}
	if a, err = Record(ctx, d, 1, Attempt{Level: 5, Technique: "split", A: 47, B: 36, Answer: -1, Slip: "timeout"}); err != nil || a.Correct {
		t.Fatalf("timeout = %+v, %v", a, err)
	}
	for _, bad := range []Attempt{
		{Level: 6, Technique: "split", A: 47, B: 36},
		{Level: 3, Technique: "magic", A: 47, B: 36},
		{Level: 3, Technique: "split", A: 9, B: 36},
		{Level: 3, Technique: "split", A: 47, B: 100},
		{Level: 3, Technique: "split", A: 47, B: 36, Slip: "typo"},
		{Level: 5, Technique: "split", A: 47, B: 36, Answer: -1},
		{Level: 5, Technique: "split", A: 47, B: 36, Answer: 5, Slip: "timeout"},
		{Level: 3, Technique: "split", A: 47, B: 36, Hints: 21},
	} {
		if _, err := Record(ctx, d, 1, bad); !errors.Is(err, errInvalid) {
			t.Errorf("accepted %+v: %v", bad, err)
		}
	}
}

func TestStats(t *testing.T) {
	d := setupTestDB(t)
	ctx := context.Background()
	if st, err := LoadStats(ctx, d, 1); err != nil || len(st.Levels) != 0 || st.Levels == nil || st.Techniques == nil {
		t.Fatalf("empty stats = %+v, %v", st, err)
	}
	for _, a := range []Attempt{
		{Level: 1, Technique: "eleven", A: 63, B: 11, Answer: 693, ResponseMS: 30000},
		{Level: 3, Technique: "round", A: 49, B: 37, Answer: 1813, ResponseMS: 9000},
		{Level: 3, Technique: "round", A: 49, B: 37, Answer: 1813, ResponseMS: 6000, Hints: 1},
		{Level: 3, Technique: "round", A: 49, B: 37, Answer: 1887, ResponseMS: 7000, Slip: "sign"},
		{Level: 4, Technique: "tens", A: 43, B: 47, Answer: 2021, ResponseMS: 4000},
	} {
		if _, err := Record(ctx, d, 1, a); err != nil {
			t.Fatal(err)
		}
	}
	st, err := LoadStats(ctx, d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Levels) != 3 || st.Levels[1].Level != 3 {
		t.Fatalf("levels = %+v", st.Levels)
	}
	l3 := st.Levels[1]
	// Best counts only answers without hints.
	if l3.Attempts != 3 || l3.Correct != 2 || l3.BestMS != 9000 || l3.Streak != 0 || l3.BestStreak != 2 {
		t.Errorf("level 3 = %+v", l3)
	}
	// Weakest first, and the guided level 1 doesn't count.
	if len(st.Techniques) != 2 || st.Techniques[0].Technique != "round" || st.Techniques[1].Technique != "tens" {
		t.Errorf("techniques = %+v", st.Techniques)
	}
	if st.Slips["sign"] != 1 || len(st.Recent) != 5 || st.Recent[0].A != 43 || st.Today.Attempts != 5 || st.Today.Correct != 4 {
		t.Errorf("slips %v, recent %d, today %+v", st.Slips, len(st.Recent), st.Today)
	}
	if other, err := LoadStats(ctx, d, 2); err != nil || len(other.Recent) != 0 {
		t.Errorf("another user sees %+v, %v", other, err)
	}
}
