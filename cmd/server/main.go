package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Robin831/Hytte/internal/allowance"
	"github.com/Robin831/Hytte/internal/api"
	"github.com/Robin831/Hytte/internal/auth"
	"github.com/Robin831/Hytte/internal/currency"
	"github.com/Robin831/Hytte/internal/daemon"
	"github.com/Robin831/Hytte/internal/db"
	"github.com/Robin831/Hytte/internal/familychat"
	"github.com/Robin831/Hytte/internal/livestream"
	"github.com/Robin831/Hytte/internal/media"
	"github.com/Robin831/Hytte/internal/offers"
	"github.com/Robin831/Hytte/internal/pokemon"
	"github.com/Robin831/Hytte/internal/races"
	"github.com/Robin831/Hytte/internal/stars"
	"github.com/Robin831/Hytte/internal/stride"
	"github.com/Robin831/Hytte/internal/suggestions"
	"github.com/Robin831/Hytte/internal/training"
	"github.com/Robin831/Hytte/internal/trips"
	"github.com/Robin831/Hytte/internal/wordfeud"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	database, err := db.Init("hytte.db")
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer database.Close()

	// Seed badge definitions on every startup (INSERT OR IGNORE is idempotent).
	if err := stars.SeedBadges(database); err != nil {
		log.Fatalf("Failed to seed badges: %v", err)
	}

	// Clean up expired sessions on startup and periodically.
	if n, err := auth.CleanExpiredSessions(database); err == nil && n > 0 {
		log.Printf("Cleaned %d expired sessions", n)
	}
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			if n, err := auth.CleanExpiredSessions(database); err == nil && n > 0 {
				log.Printf("Cleaned %d expired sessions", n)
			}
		}
	}()

	// Clean up chore photos older than 7 days on startup (goroutine started below after notifCtx).
	allowance.CleanOldCompletionPhotos(database)

	// Graceful shutdown on SIGINT/SIGTERM.
	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)

	// Start periodic push notification scheduler (streak warnings + weekly summaries).
	// The context is canceled as soon as the shutdown signal is received so background
	// work stops before the DB is closed.
	notifCtx, notifCancel := context.WithCancel(context.Background())
	go daemon.NewScheduler().Run(notifCtx, database, &http.Client{Timeout: 15 * time.Second})

	// Daily photo cleanup tied to shutdown context so it stops before the DB is closed.
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-notifCtx.Done():
				return
			case <-ticker.C:
				allowance.CleanOldCompletionPhotos(database)
			}
		}
	}()

	// Schedule weekly allowance payout generation on Sundays at 21:00 UTC.
	// Runs near end-of-week so all Sunday chores can be completed first.
	go func() {
		for {
			now := time.Now().UTC()
			daysUntilSunday := (7 - int(now.Weekday())) % 7
			var next time.Time
			if daysUntilSunday == 0 {
				todayRun := time.Date(now.Year(), now.Month(), now.Day(), 21, 0, 0, 0, time.UTC)
				if now.Before(todayRun) {
					next = todayRun
				} else {
					next = todayRun.AddDate(0, 0, 7)
				}
			} else {
				next = time.Date(now.Year(), now.Month(), now.Day()+daysUntilSunday, 21, 0, 0, 0, time.UTC)
			}
			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				allowanceHTTPClient := &http.Client{Timeout: 30 * time.Second}
				allowance.GenerateWeeklyPayouts(database, allowanceHTTPClient)
				log.Println("allowance: weekly payouts generated")
			}
		}
	}()

	// Schedule weekly savings interest payment on Sundays at 00:05 UTC.
	// Uses notifCtx so it stops cleanly on shutdown.
	go func() {
		for {
			now := time.Now().UTC()
			// time.Weekday: Sunday=0. Compute days until Sunday.
			daysUntilSunday := (7 - int(now.Weekday())) % 7
			var next time.Time
			if daysUntilSunday == 0 {
				// Today is Sunday: run at 00:05 today if still upcoming, otherwise next Sunday.
				todayRun := time.Date(now.Year(), now.Month(), now.Day(), 0, 5, 0, 0, time.UTC)
				if now.Before(todayRun) {
					next = todayRun
				} else {
					next = todayRun.AddDate(0, 0, 7)
				}
			} else {
				// Upcoming Sunday at 00:05 UTC.
				next = time.Date(now.Year(), now.Month(), now.Day()+daysUntilSunday, 0, 5, 0, 0, time.UTC)
			}
			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				ctx, cancel := context.WithTimeout(notifCtx, 30*time.Second)
				if err := stars.PayInterest(ctx, database, time.Now()); err != nil {
					log.Printf("savings: weekly interest payment error: %v", err)
				} else {
					log.Println("savings: weekly interest paid")
				}
				cancel()
			}
		}
	}()

	// Schedule nightly suggestion rotation at 03:00 Europe/Oslo.
	// For each admin user with Claude enabled, pick a rotation slice from the
	// eligible page registry and run RunSuggestionsForPages with a 30-minute
	// per-admin timeout derived from notifCtx.
	go func() {
		oslo, err := time.LoadLocation("Europe/Oslo")
		if err != nil {
			log.Printf("suggestions: failed to load Europe/Oslo timezone: %v", err)
			return
		}
		for {
			next := suggestions.NextScheduledRun(time.Now(), oslo)
			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				rows, err := database.QueryContext(notifCtx,
					`SELECT id FROM users WHERE is_admin = 1 ORDER BY id`)
				if err != nil {
					log.Printf("suggestions: query admin users: %v", err)
					continue
				}
				var adminIDs []int64
				for rows.Next() {
					var id int64
					if err := rows.Scan(&id); err != nil {
						log.Printf("suggestions: scan admin id: %v", err)
						continue
					}
					adminIDs = append(adminIDs, id)
				}
				if err := rows.Err(); err != nil {
					log.Printf("suggestions: rows iteration error: %v", err)
				}
				rows.Close()

				eligibleCtx, eligibleCancel := context.WithTimeout(notifCtx, 30*time.Second)
				eligible, err := suggestions.RotationEligible(eligibleCtx, database)
				eligibleCancel()
				if err != nil {
					log.Printf("suggestions: rotation eligible: %v", err)
					continue
				}

				for _, adminID := range adminIDs {
					if notifCtx.Err() != nil {
						break
					}
					cfg, err := training.LoadClaudeConfig(database, adminID)
					if err != nil {
						log.Printf("suggestions: load claude config for admin=%d: %v", adminID, err)
						continue
					}
					if !cfg.Enabled {
						log.Printf("suggestions: skip admin=%d (claude disabled)", adminID)
						continue
					}

					// Prune expired, duplicate, and superseded suggestions
					// before counting caps so freed slots re-enter tonight's
					// rotation rather than next month's.
					cleanupCtx, cleanupCancel := context.WithTimeout(notifCtx, 30*time.Second)
					if removed, err := suggestions.CleanupPending(cleanupCtx, database, adminID); err != nil {
						log.Printf("suggestions: cleanup for admin=%d: %v", adminID, err)
					} else if removed.Total() > 0 {
						log.Printf("suggestions: cleanup for admin=%d removed %d (expired=%d rejected=%d dupes=%d superseded=%d)",
							adminID, removed.Total(), removed.ExpiredPending, removed.ExpiredRejected, removed.Duplicates, removed.Superseded)
					}
					cleanupCancel()

					// FilterUnderCap and PickRotation are per-admin because
					// the cap counts each admin's pending suggestions
					// independently. Running them inside the per-admin loop
					// also keeps each admin's rotation fresh against any
					// suggestions the previous admin's pass may have changed.
					filterCtx, filterCancel := context.WithTimeout(notifCtx, 30*time.Second)
					underCap, err := suggestions.FilterUnderCap(filterCtx, database, adminID, eligible, suggestions.MaxPendingPerPage)
					filterCancel()
					if err != nil {
						log.Printf("suggestions: filter under cap for admin=%d: %v", adminID, err)
						continue
					}

					pickCtx, pickCancel := context.WithTimeout(notifCtx, 30*time.Second)
					rotation, err := suggestions.PickRotation(pickCtx, database, underCap, suggestions.RotationDefaultN)
					pickCancel()
					if err != nil {
						log.Printf("suggestions: pick rotation for admin=%d: %v", adminID, err)
						continue
					}

					pageSlugs := make([]string, len(rotation))
					for i, p := range rotation {
						pageSlugs[i] = p.Slug
					}

					runCtx, runCancel := context.WithTimeout(notifCtx, 30*time.Minute)
					startedAt := time.Now().UTC()
					result := suggestions.RunSuggestionsForPages(runCtx, database, cfg, adminID, rotation)

					// Run a separate Claude pass that proposes one new page idea.
					// Failures are logged and folded into the same RunResult; we
					// do not abort the rest of the schedule when this pass fails.
					newPageResult, err := suggestions.RunNewPageSuggestion(runCtx, database, cfg, adminID)
					newPageRan := true
					if err != nil {
						log.Printf("suggestions: new_page run for admin=%d: %v", adminID, err)
						result.Errors++
						// Pre-flight context errors mean the new-page pass did
						// not run at all; in that case we should not list
						// __new_page__ in page_slugs.
						if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
							newPageRan = false
						}
					}
					result.Generated += newPageResult.Generated
					result.Errors += newPageResult.Errors
					result.CostUSD += newPageResult.CostUSD
					runCancel()

					finishedAt := time.Now().UTC()
					runRow := suggestions.SuggestionRun{
						UserID:     adminID,
						StartedAt:  startedAt,
						FinishedAt: &finishedAt,
						Trigger:    suggestions.TriggerScheduled,
						PageSlugs:  suggestions.BuildPageSlugsCSV(pageSlugs, newPageRan),
						Generated:  result.Generated,
						Errors:     result.Errors,
						CostUSD:    result.CostUSD,
					}
					// Use a background context so a notifCtx cancel between
					// run and insert does not drop the audit row.
					insertCtx, insertCancel := context.WithTimeout(context.Background(), 5*time.Second)
					if _, err := suggestions.InsertSuggestionRun(insertCtx, database, runRow); err != nil {
						log.Printf("suggestions: record scheduled run for admin=%d: %v", adminID, err)
					}
					insertCancel()

					log.Printf("suggestions: nightly run for admin=%d generated=%d errors=%d cost=$%.4f pages=%v",
						adminID, result.Generated, result.Errors, result.CostUSD, pageSlugs)
				}
			}
		}
	}()

	// Schedule weekly Stride plan generation (stride.NextStrideRun — Mondays
	// 02:00 Europe/Oslo). This goroutine owns only the schedule and the set of
	// enabled athletes; everything one athlete's run does — prediction refresh,
	// macro horizon, weekly plan, per-user locking and the notification — lives
	// in stride.RunWeekly, so the manual HTTP trigger and this cron cannot
	// diverge.
	go func() {
		oslo, err := time.LoadLocation("Europe/Oslo")
		if err != nil {
			log.Printf("stride: failed to load Europe/Oslo timezone: %v", err)
			return
		}
		for {
			next := stride.NextStrideRun(time.Now(), oslo)
			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				userIDs, err := stride.EnabledUserIDs(notifCtx, database)
				if err != nil {
					log.Printf("stride: query enabled users: %v", err)
					continue
				}

				processed := 0
				for _, userID := range userIDs {
					// Stop the batch on shutdown. RunWeekly notifies the athlete
					// when a run fails, so calling it with an already-cancelled
					// context would push a spurious "generation failed" to every
					// remaining user instead of simply leaving them unprocessed.
					if notifCtx.Err() != nil {
						log.Printf("stride: shutdown during weekly run, %d of %d users processed", processed, len(userIDs))
						return
					}
					// notifCtx is passed straight through: RunWeekly bounds each
					// of its own Claude calls (300s for the plan, and the macro
					// step applies its own), so an outer per-user deadline here
					// could only cut a step short inside its own budget.
					// RunWeekly already logs every step it fails; the error is
					// per-user and deliberately not propagated, so one athlete's
					// failed run never aborts the batch.
					if err := stride.RunWeekly(notifCtx, database, userID); err != nil {
						log.Printf("stride: weekly run for user %d: %v", userID, err)
					}
					processed++
				}
				log.Printf("stride: weekly plan generation complete (%d users)", len(userIDs))
			}
		}
	}()

	// Daily EUR/NOK rate sync from Norges Bank at 06:00 Europe/Oslo
	// (Hytte-8pzb). Runs a best-effort fetch at startup so a fresh deploy has
	// a rate available, then ticks daily. Failures are logged; downstream
	// readers fall back to the latest stored rate.
	go func() {
		loc, err := time.LoadLocation("Europe/Oslo")
		if err != nil {
			// Missing tzdata shouldn't disable the sync entirely — fall back
			// to UTC so the daily tick still fires (just shifted by Oslo's
			// UTC offset). Downstream code only needs a fresh-ish rate.
			log.Printf("currency: failed to load Europe/Oslo timezone, falling back to UTC: %v", err)
			loc = time.UTC
		}
		startupCtx, startupCancel := context.WithTimeout(notifCtx, 30*time.Second)
		if err := syncCurrencyRates(startupCtx, database); err != nil {
			log.Printf("currency: startup sync failed: %v", err)
		}
		startupCancel()

		for {
			next := currency.NextDailyRun(time.Now(), loc)
			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				syncCtx, syncCancel := context.WithTimeout(notifCtx, 30*time.Second)
				if err := syncCurrencyRates(syncCtx, database); err != nil {
					log.Printf("currency: scheduled sync failed: %v", err)
				} else {
					log.Println("currency: NOK rates synced")
				}
				syncCancel()
			}
		}
	}()

	// Load the starting race catalog once (no-op after the first run).
	if err := races.SeedCatalog(context.Background(), database); err != nil {
		log.Printf("races: seed catalog failed: %v", err)
	}
	// Deadline reminders and change pushes for tracked races.
	go races.RunNotifyLoop(notifCtx, database, races.NotifyInterval)
	// Nightly research at 03:30 Oslo keeps the catalog current.
	go races.RunResearchLoop(notifCtx, database)
	// Tracked races' deadlines and race days into Google Calendar (opt-in).
	go races.RunCalendarLoop(notifCtx, database, races.CalendarSyncInterval)
	// Local races from Kondis at 05:30 Oslo, and pruning of past races nobody was in.
	go races.RunLocalSyncLoop(notifCtx, database)
	// Trip chats are deleted a month after the trip ends.
	go trips.RunChatCleanupLoop(notifCtx, database)
	// Keep a copy of who watched what on Plex.
	go media.RunWatchedLoop(notifCtx, database)
	// Wordfeud league: pushes for a new season and for results to register.
	go wordfeud.RunLeagueLoop(notifCtx, wordfeud.NewLeague(database, wordfeud.NewClient()), wordfeud.LeagueNotifyInterval)

	// Daily grocery-offer sync from the Tjek API at 06:30 Europe/Oslo
	// (Hytte-offr). Warm-runs at startup only when stored offers are stale
	// (>20h) so a redeploy doesn't re-sweep. Failures are logged; the page
	// serves the last stored offers with their fetched_at timestamp.
	go func() {
		loc, err := time.LoadLocation("Europe/Oslo")
		if err != nil {
			log.Printf("offers: failed to load Europe/Oslo timezone, falling back to UTC: %v", err)
			loc = time.UTC
		}
		startupCtx, startupCancel := context.WithTimeout(notifCtx, 5*time.Minute)
		if err := offers.SyncIfStale(startupCtx, database); err != nil {
			log.Printf("offers: startup sync failed: %v", err)
		}
		startupCancel()

		for {
			next := offers.NextDailyRun(time.Now(), loc)
			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				syncCtx, syncCancel := context.WithTimeout(notifCtx, 5*time.Minute)
				if err := offers.Sync(syncCtx, database); err != nil {
					log.Printf("offers: scheduled sync failed: %v", err)
				}
				syncCancel()
				// Push new watchlist matches right away rather than waiting
				// for the next periodic pass.
				offers.RunNotifyPass(notifCtx, database)
			}
		}
	}()

	// Watchlist match pushes for offers first seen in the last day. Runs
	// independently of the sync so matches held back by quiet hours (the
	// 06:30 sync falls inside many overnight windows) or a failed send are
	// delivered on a later pass (Hytte-x043y).
	go offers.RunNotifyLoop(notifCtx, database, offers.NotifyInterval)

	// Sweep orphaned Family Chat attachment files every hour. Files uploaded but
	// never referenced by a message row (e.g. aborted sends) are removed after
	// a 1-hour grace period that prevents racing with the upload-then-send flow.
	familychat.StartOrphanSweep(notifCtx, database, 1*time.Hour, 1*time.Hour)

	// Pokémon async scan worker (Hytte-cgsl): polls pokemon_scan_jobs for
	// queued rows and runs Claude vision in the background. Honours notifCtx
	// so it stops cleanly on shutdown.
	go pokemon.StartScanWorker(notifCtx, database)

	// Pokémon scan cleanup loop (Hytte-sx2t): wakes every hour to auto-discard
	// unresolved matched/no_match/failed scans past the user's retention
	// window and to force stuck queued/processing rows to 'failed'.
	go pokemon.StartScanCleanupLoop(notifCtx, database)

	// Check the Norwegian shops for singles in wanted sets nightly (06:30).
	go pokemon.StartOffersLoop(notifCtx, database)

	// End livestream sessions whose broadcaster stopped sending heartbeats.
	go livestream.StartReaper(notifCtx, database)

	// Schedule weekly Pokémon TCG full sync (Sunday 04:00 Europe/Oslo) and
	// a daily price refresh of owned cards (07:00 Europe/Oslo), both from
	// TCGdex. Both run in the same
	// goroutine to keep startup tidy; whichever timer fires first advances
	// independently of the other (Hytte-839c).
	go func() {
		oslo, err := time.LoadLocation("Europe/Oslo")
		if err != nil {
			log.Printf("pokemon: failed to load Europe/Oslo timezone: %v", err)
			return
		}
		// The catalogue moved from pokemontcg.io to TCGdex (Nov 2026): run the
		// first TCGdex sync right away rather than waiting for Sunday, so new
		// sets and the TCGdex links appear on deploy.
		// A failed attempt (TCGdex answers 503 now and then) is retried every
		// 15 minutes, up to eight times.
		for attempt := 0; attempt < 8; attempt++ {
			first, err := pokemon.NeedsTCGdexSync(notifCtx, database)
			if err != nil {
				log.Printf("pokemon: check tcgdex sync: %v", err)
				break
			}
			if !first {
				break
			}
			ctx, cancel := context.WithTimeout(notifCtx, 60*time.Minute)
			err = pokemon.SyncAll(ctx, database, nil)
			cancel()
			if err == nil {
				log.Println("pokemon: first TCGdex SyncAll complete")
				break
			}
			log.Printf("pokemon: first TCGdex SyncAll error (attempt %d): %v", attempt+1, err)
			select {
			case <-notifCtx.Done():
				return
			case <-time.After(15 * time.Minute):
			}
		}
		// Sets TCGdex has no logo/symbol for get Scrydex's, without waiting
		// for Sunday's sync.
		artCtx, artCancel := context.WithTimeout(notifCtx, 5*time.Minute)
		if err := pokemon.FillMissingSetArt(artCtx, database, nil); err != nil {
			log.Printf("pokemon: fill missing set art: %v", err)
		}
		artCancel()
		for {
			now := time.Now()
			nextFull := pokemon.NextWeeklySync(now, oslo)
			nextPrice := pokemon.NextDailyPriceRefresh(now, oslo)

			var next time.Time
			full := false
			if nextFull.Before(nextPrice) {
				next = nextFull
				full = true
			} else {
				next = nextPrice
			}

			timer := time.NewTimer(time.Until(next))
			select {
			case <-notifCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
				ctx, cancel := context.WithTimeout(notifCtx, 60*time.Minute)
				client := pokemon.NewTCGdexClient()
				if full {
					if err := pokemon.SyncAll(ctx, database, client); err != nil {
						log.Printf("pokemon: weekly SyncAll error: %v", err)
					} else {
						log.Println("pokemon: weekly SyncAll complete")
					}
				} else {
					if err := pokemon.RefreshPrices(ctx, database, client); err != nil {
						log.Printf("pokemon: daily price refresh error: %v", err)
					} else {
						log.Println("pokemon: daily price refresh complete")
					}
				}
				cancel()
			}
		}
	}()

	router := api.NewRouter(database)

	srv := &http.Server{
		Addr:    ":" + port,
		Handler: router,
	}

	go func() {
		log.Printf("Hytte server starting on :%s", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server error: %v", err)
		}
	}()

	<-done
	notifCancel() // Stop scheduler before shutting down the DB.
	log.Println("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("Server shutdown failed: %v", err)
	}

	log.Println("Server stopped")
}

// syncCurrencyRates mirrors NOK rates for every currency race prices use
// (EUR included). If the multi-currency request fails, it still refreshes
// EUR/NOK on its own so the Pokémon NOK prices never go stale.
func syncCurrencyRates(ctx context.Context, db *sql.DB) error {
	err := currency.SyncRates(ctx, db)
	if err == nil {
		return nil
	}
	if eurErr := currency.SyncEURNOK(ctx, db); eurErr != nil {
		return fmt.Errorf("%v; EUR/NOK fallback: %w", err, eurErr)
	}
	return fmt.Errorf("multi-currency sync failed (EUR/NOK refreshed): %w", err)
}
