package workhours

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A Saturday with only a to-flex session: nothing reported, no standard day,
// and the whole duration goes to the flex pool unrounded.
func TestCalculateDay_ToFlexOnlyDay(t *testing.T) {
	day := WorkDay{
		Date:  "2026-12-05",
		Lunch: true, // lunch is regular-time only, so it must not apply here
		Sessions: []WorkSession{
			{StartTime: "10:00", EndTime: "11:20", ToFlex: true},
		},
	}
	sum, err := CalculateDay(day, DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if sum.FlexMinutes != 80 || sum.GrossMinutes != 0 || sum.ReportedMinutes != 0 || sum.RemainderMinutes != 0 {
		t.Fatalf("flex %d gross %d reported %d remainder %d", sum.FlexMinutes, sum.GrossMinutes, sum.ReportedMinutes, sum.RemainderMinutes)
	}
	if sum.LunchMinutes != 0 || sum.StandardMinutes != 0 || sum.BalanceMinutes != 0 {
		t.Fatalf("lunch %d standard %d balance %d, want all 0", sum.LunchMinutes, sum.StandardMinutes, sum.BalanceMinutes)
	}
}

// On a normal work day a to-flex session sits beside the regular ones: lunch
// and rounding apply to the regular time only.
func TestCalculateDay_ToFlexBesideRegular(t *testing.T) {
	day := WorkDay{
		Date:  "2026-12-03",
		Lunch: true,
		Sessions: []WorkSession{
			{StartTime: "08:00", EndTime: "16:10"},               // 490 regular
			{StartTime: "20:00", EndTime: "20:45", ToFlex: true}, // 45 flex
		},
	}
	sum, err := CalculateDay(day, DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	// 490 - 30 lunch = 460 → 450 reported, 10 remainder.
	if sum.GrossMinutes != 490 || sum.NetMinutes != 460 || sum.ReportedMinutes != 450 || sum.RemainderMinutes != 10 {
		t.Fatalf("gross %d net %d reported %d remainder %d", sum.GrossMinutes, sum.NetMinutes, sum.ReportedMinutes, sum.RemainderMinutes)
	}
	if sum.FlexMinutes != 45 || sum.StandardMinutes != 450 || sum.BalanceMinutes != 0 {
		t.Fatalf("flex %d standard %d balance %d", sum.FlexMinutes, sum.StandardMinutes, sum.BalanceMinutes)
	}
	pool := CalculateFlexPool([]DaySummary{sum}, 30)
	if pool.TotalMinutes != 55 || pool.ToNextInterval != 5 {
		t.Fatalf("pool = %+v, want 55 total, 5 to next", pool)
	}
}

// The flag round-trips through storage, the punch-out handler sets it, and
// the flex pool endpoint counts it.
func TestToFlexSessionReachesFlexPool(t *testing.T) {
	db := setupTestDB(t)
	today := time.Now().UTC().Format("2006-01-02")

	if _, err := CreateOpenSession(db, 1, today, "10:00"); err != nil {
		t.Fatal(err)
	}
	req := withUser(httptest.NewRequest("POST", "/api/workhours/punch-out",
		jsonBody(t, map[string]any{"end_time": "11:30", "to_flex": true})), testUser)
	rec := httptest.NewRecorder()
	PunchOutHandler(db).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("punch-out: %d %s", rec.Code, rec.Body.String())
	}

	day, err := GetDay(db, 1, today)
	if err != nil || day == nil || len(day.Sessions) != 1 || !day.Sessions[0].ToFlex {
		t.Fatalf("day = %+v, err %v", day, err)
	}

	// Flip it off and on again through UpdateSessionWithFlex.
	s := day.Sessions[0]
	if err := UpdateSessionWithFlex(db, s.ID, 1, s.StartTime, s.EndTime, s.SortOrder, false, false, false); err != nil {
		t.Fatal(err)
	}
	if day, _ = GetDay(db, 1, today); day.Sessions[0].ToFlex {
		t.Fatal("to_flex still set after update")
	}
	if err := UpdateSessionWithFlex(db, s.ID, 1, s.StartTime, s.EndTime, s.SortOrder, false, false, true); err != nil {
		t.Fatal(err)
	}

	rec = httptest.NewRecorder()
	FlexPoolHandler(db).ServeHTTP(rec, withUser(httptest.NewRequest("GET", "/api/workhours/flex", nil), testUser))
	var body struct {
		Flex FlexPoolResult `json:"flex"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Flex.TotalMinutes != 90 {
		t.Fatalf("flex pool = %d, want 90", body.Flex.TotalMinutes)
	}
}
