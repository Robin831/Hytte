// Package multiply stores practice results for the mental-multiplication
// trainer (two numbers between 10 and 100) and serves stats per level and per
// technique. Techniques, working and hints live in the frontend; the server
// works out the product itself, so stats can't be fooled by a client bug.
package multiply

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"time"

	"github.com/Robin831/Hytte/internal/auth"
	"github.com/go-chi/chi/v5"
)

var (
	errInvalid = errors.New("invalid")
	validSlips = map[string]bool{"": true, "place": true, "sign": true, "cross": true, "group": true,
		"carry": true, "ones": true, "unknown": true, "timeout": true}
	validTechniques = map[string]bool{"eleven": true, "tens": true, "square": true, "hundred": true,
		"teens": true, "halve": true, "squares": true, "round": true, "split": true}
)

// Attempt is one answered product. Technique is the easiest one for the pair,
// which is what the stats are grouped by; the player may have used another.
type Attempt struct {
	Level      int    `json:"level"`
	Technique  string `json:"technique"`
	A          int    `json:"a"`
	B          int    `json:"b"`
	Answer     int    `json:"answer"` // -1 = time ran out
	ResponseMS int    `json:"response_ms"`
	Hints      int    `json:"hints"` // hints taken plus missed steps
	Slip       string `json:"slip"`
	Correct    bool   `json:"correct"`
	CreatedAt  string `json:"created_at,omitempty"`
}

// Record stores an attempt; correctness is always a × b.
func Record(ctx context.Context, db *sql.DB, userID int64, a Attempt) (Attempt, error) {
	if a.Level < 1 || a.Level > 5 || !validTechniques[a.Technique] || !validSlips[a.Slip] ||
		a.A < 10 || a.A > 99 || a.B < 10 || a.B > 99 ||
		a.Answer < -1 || a.Answer > 999_999 || (a.Answer == -1) != (a.Slip == "timeout") ||
		a.ResponseMS < 0 || a.ResponseMS > 3_600_000 || a.Hints < 0 || a.Hints > 20 {
		return a, errInvalid
	}
	a.Correct = a.Answer == a.A*a.B
	if a.Correct {
		a.Slip = ""
	}
	_, err := db.ExecContext(ctx, `INSERT INTO multiply_attempts (user_id, level, technique, a, b, answer, correct, response_ms, hints, slip, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, a.Level, a.Technique, a.A, a.B, a.Answer, a.Correct, a.ResponseMS, a.Hints, a.Slip, time.Now().UTC())
	return a, err
}

// Summary is the results of one level or one technique.
type Summary struct {
	Level      int     `json:"level,omitempty"`
	Technique  string  `json:"technique,omitempty"`
	Attempts   int     `json:"attempts"`
	Correct    int     `json:"correct"`
	Accuracy   float64 `json:"accuracy"`
	MedianMS   int     `json:"median_ms"` // over correct answers
	BestMS     int     `json:"best_ms"`   // fastest correct answer without hints
	Streak     int     `json:"streak"`    // current run of correct answers
	BestStreak int     `json:"best_streak"`

	times []int
}

func (s *Summary) add(a Attempt) {
	s.Attempts++
	if !a.Correct {
		s.Streak = 0
		return
	}
	s.Correct++
	s.times = append(s.times, a.ResponseMS)
	if a.Hints == 0 && (s.BestMS == 0 || a.ResponseMS < s.BestMS) {
		s.BestMS = a.ResponseMS
	}
	s.Streak++
	s.BestStreak = max(s.BestStreak, s.Streak)
}

func (s *Summary) finish() Summary {
	s.Accuracy = float64(s.Correct) / float64(s.Attempts)
	if n := len(s.times); n > 0 {
		sort.Ints(s.times)
		s.MedianMS = s.times[n/2]
	}
	return *s
}

// DayCount is one day's practice.
type DayCount struct {
	Day      string `json:"day"`
	Attempts int    `json:"attempts"`
	Correct  int    `json:"correct"`
}

// Stats is the GET /api/math/multiply/stats response.
type Stats struct {
	Levels     []Summary      `json:"levels"`
	Techniques []Summary      `json:"techniques"` // weakest first; guided level 1 left out
	Slips      map[string]int `json:"slips"`      // wrong answers by likely slip
	Recent     []Attempt      `json:"recent"`
	Today      DayCount       `json:"today"`
	Daily      []DayCount     `json:"daily"` // last 30 days
}

// LoadStats computes the user's stats.
func LoadStats(ctx context.Context, db *sql.DB, userID int64) (*Stats, error) {
	rows, err := db.QueryContext(ctx, `SELECT level, technique, a, b, answer, correct, response_ms, hints, slip, created_at
		FROM multiply_attempts WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	oslo, err := time.LoadLocation("Europe/Oslo")
	if err != nil {
		oslo = time.UTC
	}
	now := time.Now().In(oslo)
	today := now.Format("2006-01-02")
	since := now.AddDate(0, 0, -29).Format("2006-01-02")

	st := &Stats{Levels: []Summary{}, Techniques: []Summary{}, Slips: map[string]int{}, Recent: []Attempt{},
		Today: DayCount{Day: today}, Daily: []DayCount{}}
	levels := map[int]*Summary{}
	techniques := map[string]*Summary{}
	daily := map[string]*DayCount{}
	var all []Attempt
	for rows.Next() {
		var a Attempt
		var at time.Time
		if err := rows.Scan(&a.Level, &a.Technique, &a.A, &a.B, &a.Answer, &a.Correct, &a.ResponseMS, &a.Hints, &a.Slip, &at); err != nil {
			return nil, err
		}
		a.CreatedAt = at.UTC().Format(time.RFC3339)
		all = append(all, a)
		if levels[a.Level] == nil {
			levels[a.Level] = &Summary{Level: a.Level}
		}
		levels[a.Level].add(a)
		if a.Level > 1 {
			if techniques[a.Technique] == nil {
				techniques[a.Technique] = &Summary{Technique: a.Technique}
			}
			techniques[a.Technique].add(a)
		}
		if !a.Correct && a.Slip != "" {
			st.Slips[a.Slip]++
		}
		if day := at.In(oslo).Format("2006-01-02"); day >= since {
			if daily[day] == nil {
				daily[day] = &DayCount{Day: day}
			}
			daily[day].Attempts++
			if a.Correct {
				daily[day].Correct++
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, s := range levels {
		st.Levels = append(st.Levels, s.finish())
	}
	sort.Slice(st.Levels, func(i, j int) bool { return st.Levels[i].Level < st.Levels[j].Level })
	for _, s := range techniques {
		st.Techniques = append(st.Techniques, s.finish())
	}
	sort.Slice(st.Techniques, func(i, j int) bool {
		x, y := st.Techniques[i], st.Techniques[j]
		if x.Accuracy != y.Accuracy {
			return x.Accuracy < y.Accuracy
		}
		if x.MedianMS != y.MedianMS {
			return x.MedianMS > y.MedianMS
		}
		return x.Technique < y.Technique
	})
	for i := len(all) - 1; i >= 0 && len(st.Recent) < 20; i-- {
		st.Recent = append(st.Recent, all[i])
	}
	for _, d := range daily {
		st.Daily = append(st.Daily, *d)
	}
	sort.Slice(st.Daily, func(i, j int) bool { return st.Daily[i].Day < st.Daily[j].Day })
	if d := daily[today]; d != nil {
		st.Today = *d
	}
	return st, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("multiply: encode: %v", err)
	}
}

// RegisterRoutes mounts the API; gate it with the "gangesprint" feature.
func RegisterRoutes(r chi.Router, db *sql.DB) {
	r.Post("/math/multiply/attempts", func(w http.ResponseWriter, r *http.Request) {
		var a Attempt
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		saved, err := Record(r.Context(), db, auth.UserFromContext(r.Context()).ID, a)
		if errors.Is(err, errInvalid) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid attempt"})
			return
		}
		if err != nil {
			log.Printf("multiply: record: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save"})
			return
		}
		writeJSON(w, http.StatusCreated, saved)
	})
	r.Get("/math/multiply/stats", func(w http.ResponseWriter, r *http.Request) {
		st, err := LoadStats(r.Context(), db, auth.UserFromContext(r.Context()).ID)
		if err != nil {
			log.Printf("multiply: stats: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load stats"})
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
}
