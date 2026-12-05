package workhours

import (
	"fmt"
	"strconv"
	"strings"
)

// parseHHMM parses a "HH:MM" string and returns total minutes since midnight.
func parseHHMM(t string) (int, error) {
	parts := strings.SplitN(t, ":", 2)
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid time format %q: expected HH:MM", t)
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour in time %q", t)
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute in time %q", t)
	}
	return h*60 + m, nil
}

// ValidateHHMM returns an error if the given string is not a valid HH:MM time.
func ValidateHHMM(t string) error {
	_, err := parseHHMM(t)
	return err
}

// ValidateSessionTimes checks that a session's start/end pair is consistent with
// its crossesMidnight flag. Both times must already be valid HH:MM strings.
//
// Without the flag the end must be strictly after the start (the long-standing
// rule). With the flag the end belongs to the next calendar day, so it must be
// strictly before the start — that rules out sessions of 24h or more, which the
// flag is not meant to express.
func ValidateSessionTimes(startTime, endTime string, crossesMidnight bool) error {
	start, err := parseHHMM(startTime)
	if err != nil {
		return err
	}
	end, err := parseHHMM(endTime)
	if err != nil {
		return err
	}
	if crossesMidnight {
		if end >= start {
			return fmt.Errorf("end_time must be before start_time when crosses_midnight is set")
		}
		return nil
	}
	if end <= start {
		return fmt.Errorf("end_time must be after start_time")
	}
	return nil
}

// minutesPerDay is the number of minutes added to a session that runs past
// midnight, since its end time belongs to the following calendar day.
const minutesPerDay = 24 * 60

// SessionDurationMinutes returns the duration in minutes of a session running
// from startTime to endTime. When crossesMidnight is set the end time belongs to
// the next calendar day, so a full day is added before the subtraction — the
// whole duration still belongs to the day the session started on. Returns 0 if
// end is not after start (e.g. malformed entry).
//
// This is the single source of truth for session durations; other packages that
// roll up work hours (for example salary) must go through it so the
// crosses_midnight rule cannot drift between call sites.
func SessionDurationMinutes(startTime, endTime string, crossesMidnight bool) (int, error) {
	start, end, err := sessionBounds(startTime, endTime, crossesMidnight)
	if err != nil {
		return 0, err
	}
	return max(end-start, 0), nil
}

// sessionBounds converts a session's HH:MM bounds to minutes since the start
// of the day the session started on. When crossesMidnight is set the end time
// belongs to the next calendar day, so a full day is added to it. This is the
// only place the crosses_midnight rule is applied; durations and overlap
// checks both build on it. end may be <= start for a malformed row stored
// without the flag — callers treat that as an empty session.
func sessionBounds(startTime, endTime string, crossesMidnight bool) (int, int, error) {
	start, err := parseHHMM(startTime)
	if err != nil {
		return 0, 0, fmt.Errorf("start_time: %w", err)
	}
	end, err := parseHHMM(endTime)
	if err != nil {
		return 0, 0, fmt.Errorf("end_time: %w", err)
	}
	if crossesMidnight {
		end += minutesPerDay
	}
	return start, end, nil
}

// sessionsOverlap reports whether two sessions on the same work day overlap in
// wall-clock time. Intervals are half-open ([start, end)), so back-to-back
// sessions where one ends exactly when the next starts do not overlap.
//
// Both sessions are placed on the timeline of the day they started on, so a
// crosses-midnight session's tail (minutes >= 1440) is never compared with an
// early-morning session on the same day: 22:00-02:00 and 01:00-03:00 on day D
// do not overlap, because the latter is on D while the former's tail is on
// D+1. Sessions on the following day are not checked at all — overlap is only
// detected within a single work day.
//
// Malformed times and empty sessions (end not after start, e.g. a legacy row
// with end <= start but no crosses_midnight flag, which counts as 0 minutes in
// CalculateDay) never count as overlapping.
func sessionsOverlap(aStart, aEnd string, aCrossesMidnight bool, bStart, bEnd string, bCrossesMidnight bool) bool {
	as, ae, err := sessionBounds(aStart, aEnd, aCrossesMidnight)
	if err != nil || ae <= as {
		return false
	}
	bs, be, err := sessionBounds(bStart, bEnd, bCrossesMidnight)
	if err != nil || be <= bs {
		return false
	}
	return as < be && bs < ae
}

// sessionMinutes returns the duration of a session in minutes.
func sessionMinutes(s WorkSession) (int, error) {
	return SessionDurationMinutes(s.StartTime, s.EndTime, s.CrossesMidnight)
}

// CalculateDay computes gross/net/reported hours and remainder for a work day.
//
// Calculation:
//
//	gross   = sum of regular session durations
//	flex    = sum of to-flex session durations → straight to flex pool
//	deduct  = lunch (if checked) + custom deductions (regular time only)
//	net     = gross - deduct  (clamped to 0)
//	reported = floor(net / rounding) * rounding
//	remainder = net - reported  → goes to flex pool
//
// A day with to-flex sessions and no regular ones is not a work day: its
// standard is 0, so it adds to the flex pool without a negative balance.
//
// A TypeScript mirror exists at web/src/pages/workhours/calculateDay.ts; the
// two must change together (its test file replays the cases in
// calculator_test.go).
func CalculateDay(day WorkDay, settings UserSettings) (DaySummary, error) {
	rounding := settings.RoundingMinutes
	if rounding <= 0 {
		rounding = 30
	}

	gross := 0
	flex := 0
	regular := 0
	for _, s := range day.Sessions {
		min, err := sessionMinutes(s)
		if err != nil {
			return DaySummary{}, fmt.Errorf("session %d: %w", s.ID, err)
		}
		if s.ToFlex {
			flex += min
			continue
		}
		gross += min
		regular++
	}

	lunchMin := 0
	if day.Lunch && regular > 0 {
		lunchMin = settings.LunchMinutes
	}

	customMin := 0
	for _, d := range day.Deductions {
		customMin += d.Minutes
	}

	net := max(gross-lunchMin-customMin, 0)

	reportedMin := (net / rounding) * rounding
	reportedHours := float64(reportedMin) / 60.0
	remainder := net - reportedMin

	standard := settings.StandardDayMinutes
	if regular == 0 && flex > 0 {
		standard = 0
	}
	balance := reportedMin - standard

	return DaySummary{
		Date:             day.Date,
		GrossMinutes:     gross,
		LunchMinutes:     lunchMin,
		DeductionMinutes: customMin,
		NetMinutes:       net,
		ReportedMinutes:  reportedMin,
		ReportedHours:    reportedHours,
		RemainderMinutes: remainder,
		FlexMinutes:      flex,
		StandardMinutes:  standard,
		BalanceMinutes:   balance,
	}, nil
}

// CalculateFlexPool sums the remainder and to-flex minutes across all provided
// day summaries and returns the running total along with how many more minutes are
// needed to reach the next rounding threshold.
func CalculateFlexPool(summaries []DaySummary, rounding int) FlexPoolResult {
	if rounding <= 0 {
		rounding = 30
	}
	total := 0
	for _, s := range summaries {
		total += s.RemainderMinutes + s.FlexMinutes
	}

	toNext := 0
	if total > 0 {
		mod := total % rounding
		if mod != 0 {
			toNext = rounding - mod
		}
	}

	return FlexPoolResult{
		TotalMinutes:   total,
		ToNextInterval: toNext,
	}
}
