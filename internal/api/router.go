package api

import (
	"database/sql"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Robin831/Hytte/internal/allowance"
	"github.com/Robin831/Hytte/internal/auth"
	"github.com/Robin831/Hytte/internal/budget"
	"github.com/Robin831/Hytte/internal/calendar"
	"github.com/Robin831/Hytte/internal/chat"
	"github.com/Robin831/Hytte/internal/creditcard"
	"github.com/Robin831/Hytte/internal/dashboard"
	"github.com/Robin831/Hytte/internal/doomsday"
	"github.com/Robin831/Hytte/internal/export"
	"github.com/Robin831/Hytte/internal/family"
	"github.com/Robin831/Hytte/internal/familychat"
	"github.com/Robin831/Hytte/internal/forge"
	"github.com/Robin831/Hytte/internal/grocery"
	"github.com/Robin831/Hytte/internal/homework"
	"github.com/Robin831/Hytte/internal/infra"
	"github.com/Robin831/Hytte/internal/kiosk"
	"github.com/Robin831/Hytte/internal/lactate"
	"github.com/Robin831/Hytte/internal/links"
	"github.com/Robin831/Hytte/internal/livestream"
	mathgame "github.com/Robin831/Hytte/internal/math"
	"github.com/Robin831/Hytte/internal/media"
	"github.com/Robin831/Hytte/internal/multiply"
	"github.com/Robin831/Hytte/internal/netatmo"
	"github.com/Robin831/Hytte/internal/news"
	"github.com/Robin831/Hytte/internal/notes"
	"github.com/Robin831/Hytte/internal/offers"
	"github.com/Robin831/Hytte/internal/pokemon"
	"github.com/Robin831/Hytte/internal/push"
	"github.com/Robin831/Hytte/internal/races"
	"github.com/Robin831/Hytte/internal/recipes"
	"github.com/Robin831/Hytte/internal/salary"
	"github.com/Robin831/Hytte/internal/settings"
	"github.com/Robin831/Hytte/internal/skywatch"
	"github.com/Robin831/Hytte/internal/socks"
	"github.com/Robin831/Hytte/internal/stars"
	"github.com/Robin831/Hytte/internal/stride"
	"github.com/Robin831/Hytte/internal/suggestions"
	"github.com/Robin831/Hytte/internal/tasks"
	"github.com/Robin831/Hytte/internal/training"
	"github.com/Robin831/Hytte/internal/transit"
	"github.com/Robin831/Hytte/internal/trips"
	"github.com/Robin831/Hytte/internal/vault"
	"github.com/Robin831/Hytte/internal/verksted"
	"github.com/Robin831/Hytte/internal/wardrobe"
	"github.com/Robin831/Hytte/internal/weather"
	"github.com/Robin831/Hytte/internal/webhooks"
	"github.com/Robin831/Hytte/internal/wordfeud"
	"github.com/Robin831/Hytte/internal/workhours"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

// NewRouter creates and configures the Chi router with API routes and static
// file serving for the SPA frontend.
func NewRouter(db *sql.DB) http.Handler {
	r := chi.NewRouter()
	webhookHub := webhooks.NewHub()

	// Wire up race-matching callback to break the training→stride import cycle.
	training.OnRaceClassified = func(db *sql.DB, workoutID, userID int64, workoutDate string, distanceMeters float64) error {
		result, err := stride.TryMatchRaceForWorkout(db, workoutID, userID, workoutDate, distanceMeters)
		if err != nil {
			return err
		}
		switch result.Status {
		case "linked":
			log.Printf("Auto-linked workout %d to race %d (%s)", workoutID, result.RaceID, result.RaceName)
		case "ambiguous":
			log.Printf("Ambiguous race match for workout %d: %d candidates found", workoutID, result.Candidates)
			// Tag the workout so the frontend can surface a confirmation prompt.
			if tagErr := training.AddAITags(db, workoutID, userID, []string{"ai:race:ambiguous"}); tagErr != nil {
				log.Printf("Failed to tag ambiguous race match for workout %d: %v", workoutID, tagErr)
			}
		}
		return nil
	}

	// Wire up the Stride re-evaluation callback so saving a workout_context
	// triggers an immediate evaluation for the workout's date. Nothing else
	// evaluates on a schedule — the nightly cron is gone — so this callback and
	// the per-day "Re-run evaluation" button are the only triggers. Same
	// cycle-breaking pattern as the race-matching callback above.
	training.OnContextSavedReevaluateStride = stride.ReEvaluateDate

	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"http://localhost:*", "https://localhost:*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// Forge dashboard — read-only connection to the forge state database.
	// May be nil if forge is not installed; handlers degrade gracefully.
	// Mutation commands use exec.Command or fire-and-forget socket writes
	// instead of the IPC client, eliminating the 5s read timeout (Hytte-e535).
	forgeDB, err := forge.Open()
	if err != nil {
		log.Printf("forge: state DB unavailable (%v) — stateful /api/forge endpoints may return 503 or degrade", err)
	}

	// Wordfeud API client and cache (shared across requests).
	wfClient := wordfeud.NewClient()
	wfCache := wordfeud.NewGameCache()
	wfLeague := wordfeud.NewLeague(db, wfClient)

	// Wordfeud dictionary (lazily loaded on first request).
	// Path can be overridden via WORDFEUD_DICT_PATH env var. When unset, it defaults to
	// data/nsf2026.txt, preferring a file located next to the executable when present,
	// otherwise falling back to data/nsf2026.txt relative to the current working directory.
	wfDictPath := os.Getenv("WORDFEUD_DICT_PATH")
	if wfDictPath == "" {
		wfDictPath = "data/nsf2026.txt"
		if exe, err := os.Executable(); err == nil {
			candidate := filepath.Join(filepath.Dir(exe), wfDictPath)
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				wfDictPath = candidate
			}
		}
	}
	wfDict := wordfeud.NewDictionary(wfDictPath)

	// Infrastructure module registry pre-populated with built-in modules.
	infraRegistry := infra.NewDefaultRegistry(db)

	// Google Calendar client (token management + event caching).
	calendarClient := calendar.NewClient(db)

	// Transit service (Entur API client with 30-second departure cache).
	transitSvc := transit.NewService()

	// News service (RSS aggregator with 10-minute per-feed cache).
	newsSvc := news.NewService()

	// Netatmo weather station client (5-minute API response cache).
	netatmoOAuth := netatmo.ClientFromEnv()
	netatmoClient := netatmo.NewClient(netatmoOAuth, db)

	// API routes.
	r.Route("/api", func(r chi.Router) {
		// Public routes — no authentication required.
		r.Get("/health", HealthHandler(db))
		r.Get("/auth/google/login", auth.GoogleLoginHandler())
		r.Get("/auth/google/callback", auth.GoogleCallbackHandler(db))
		r.Post("/auth/logout", auth.LogoutHandler(db))

		// Weather (public — no auth needed for forecasts).
		weatherSvc := weather.NewService()
		r.Get("/weather/forecast", weatherSvc.ForecastHandler())
		r.Get("/weather/locations", weather.LocationsHandler())
		r.Get("/weather/search", weatherSvc.SearchHandler())
		r.Get("/weather/reverse", weatherSvc.ReverseHandler())
		r.Get("/weather/sun", weatherSvc.SunHandler())

		// Livestream share links (Hytte-krwxy v2) — the share token is the
		// credential, so these sit outside the auth groups.
		livestream.RegisterPublicRoutes(r, db)

		// Push notifications — public VAPID key endpoint.
		r.Get("/push/vapid-key", push.VAPIDKeyHandler(db))

		// Kiosk data endpoint — authenticated by ?token= query parameter via KioskAuth.
		r.Group(func(r chi.Router) {
			r.Use(kiosk.KioskAuth(db))
			r.Get("/kiosk/data", kiosk.DataHandler(db, transitSvc, netatmoClient, weatherSvc))
		})

		// /auth/me uses OptionalAuth (returns user if logged in, null otherwise).
		r.Group(func(r chi.Router) {
			r.Use(auth.OptionalAuth(db))
			r.Get("/auth/me", auth.MeHandler(db))
		})

		// Test auth endpoint — only available when HYTTE_TEST_AUTH=1.
		// Creates a test admin user and session for automated testing (e.g. QuestGiver).
		if os.Getenv("HYTTE_TEST_AUTH") == "1" {
			r.Post("/auth/test-login", auth.TestLoginHandler(db))
		}

		// Webhook receiver — public, no auth required.
		// Accepts any HTTP method so external services can POST/PUT/etc.
		r.HandleFunc("/hooks/{endpointID}", webhooks.ReceiveWebhook(db, webhookHub))

		// Upload route — accepts bearer token (HYTTE_UPLOAD_TOKEN) or session cookie.
		// Bearer token is checked first; a wrong or absent token falls through to
		// session-cookie auth. Pulled out of the RequireAuth group so it can use
		// RequireAuthOrToken instead.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAuthOrToken(db))
			r.Use(auth.WithFeatures(db))
			r.Use(auth.RequireFeature(db, "training"))
			r.Post("/training/upload", training.UploadHandler(db))
		})

		// All other API routes require authentication by default.
		r.Group(func(r chi.Router) {
			r.Use(auth.RequireAuth(db))
			// Load the user's feature map once and cache it in the request
			// context so nested RequireFeature checks share a single DB query.
			r.Use(auth.WithFeatures(db))

			// Admin routes — require admin access.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireAdmin())
				r.Get("/admin/users", auth.AdminListUsersHandler(db))

				// Media server: Sonarr, Radarr, SABnzbd and Plex.
				media.RegisterRoutes(r, db)

				// Partners for single socks; uses Claude.
				socks.RegisterRoutes(r, db)

				r.Put("/admin/users/{id}/features", auth.AdminSetFeatureHandler(db))
				r.Get("/admin/invites", auth.AdminListInvitesHandler(db))
				r.Post("/admin/invites", auth.AdminAddInviteHandler(db))
				r.Delete("/admin/invites", auth.AdminDeleteInviteHandler(db))
				r.Post("/admin/stars/award", stars.AdminAwardStarsHandler(db))

				// Pokémon TCG: manual full metadata + price sync trigger.
				// Long-running work runs in a detached goroutine; the handler
				// returns 202 Accepted immediately (Hytte-839c).
				r.Post("/pokemon/admin/sync", pokemon.AdminSyncHandler(db))

				// AI prompt management — admin only.
				r.Get("/settings/ai-prompts", settings.GetAIPromptsHandler(db))
				r.Put("/settings/ai-prompts/{key}", settings.PutAIPromptHandler(db))
				r.Delete("/settings/ai-prompts/{key}", settings.DeleteAIPromptHandler(db))

				// Kiosk token management — admin only.
				r.Post("/kiosk/tokens", kiosk.CreateTokenHandler(db))
				r.Get("/kiosk/tokens", kiosk.ListTokensHandler(db))
				r.Delete("/kiosk/tokens/{id}", kiosk.DeleteTokenHandler(db))
				r.Put("/kiosk/tokens/{id}/dim", kiosk.UpdateTokenDimHandler(db))

				// Suggestions: AI-generated page improvement ideas — admin only.
				r.Get("/suggestions", suggestions.ListHandler(db))
				r.Post("/suggestions", suggestions.CreateHandler(db))
				r.Post("/suggestions/run", suggestions.RunHandler(db))
				r.Post("/suggestions/run/{id}/cancel", suggestions.CancelHandler(db))
				r.Get("/suggestions/runs", suggestions.RunsHandler(db))
				r.Post("/suggestions/{id}/reject", suggestions.RejectHandler(db))
				r.Post("/suggestions/{id}/plan", suggestions.PlanHandler(db))
				r.Post("/suggestions/{id}/bead", suggestions.CreateBeadHandler(db))
				r.Get("/suggestions/pages", suggestions.PagesHandler(db))
				r.Patch("/suggestions/pages/{slug}", suggestions.UpdatePageSettingsHandler(db))

				// Forge dashboard — admin only, registered only when FEATURE_FORGE_DASHBOARD=1.
				// The feature flag is evaluated at startup; when disabled, these routes are
				// not registered and return 404.
				if os.Getenv("FEATURE_FORGE_DASHBOARD") == "1" {
					r.Get("/forge/status", forge.StatusHandler(forgeDB))
					r.Get("/forge/workers", forge.WorkersHandler(forgeDB))
					r.Get("/forge/queue", forge.QueueHandler(forgeDB))
					r.Get("/forge/queue/all", forge.FullQueueHandler(forgeDB))
					r.Get("/forge/prs", forge.PRsHandler(forgeDB))
					r.Get("/forge/prs/closed", forge.ClosedPRsHandler(forgeDB))
					r.Post("/forge/prs/{id}/merge", forge.MergePRHandler(forgeDB))
					r.Post("/forge/prs/{id}/bellows", forge.BellowsPRHandler(forgeDB))
					r.Post("/forge/prs/{id}/approve", forge.ApprovePRHandler(forgeDB))
					r.Post("/forge/prs/{id}/fix-comments", forge.FixCommentsPRHandler(forgeDB))
					r.Post("/forge/prs/{id}/fix-ci", forge.FixCIPRHandler(forgeDB))
					r.Post("/forge/prs/{id}/fix-conflicts", forge.FixConflictsPRHandler(forgeDB))
					r.Post("/forge/prs/{id}/reset-counters", forge.ResetCountersPRHandler(forgeDB))
					r.Post("/forge/prs/{id}/close", forge.ClosePRHandler(forgeDB))
					r.Get("/forge/prs/all", forge.AllPRsHandler(forgeDB))
					r.Post("/forge/ext-prs/approve", forge.ApproveExternalPRHandler())
					r.Post("/forge/ext-prs/merge", forge.MergeExternalPRHandler())
					r.Post("/forge/ext-prs/fix-comments", forge.FixCommentsExternalPRHandler(forgeDB))
					r.Post("/forge/ext-prs/fix-ci", forge.FixCIExternalPRHandler(forgeDB))
					r.Post("/forge/ext-prs/fix-conflicts", forge.FixConflictsExternalPRHandler(forgeDB))
					r.Post("/forge/ext-prs/bellows", forge.BellowsExternalPRHandler(forgeDB))
					r.Post("/forge/ext-prs/reset-counters", forge.ResetCountersExternalPRHandler(forgeDB))
					r.Get("/forge/events", forge.EventsHandler(forgeDB))
					r.Get("/forge/events/page", forge.EventsPageHandler(forgeDB))
					r.Get("/forge/ingots", forge.IngotsHandler(forgeDB))
					r.Get("/forge/anvils/health", forge.AnvilHealthHandler(forgeDB))
					r.Get("/forge/costs", forge.CostsHandler(forgeDB))
					r.Get("/forge/costs/trend", forge.CostsTrendHandler(forgeDB))
					r.Get("/forge/costs/beads", forge.TopBeadCostsHandler(forgeDB))
					r.Get("/forge/costs/beads/{beadID}", forge.BeadCostByIDHandler(forgeDB))
					r.Get("/forge/costs/anvils", forge.AnvilCostsHandler(forgeDB))
					r.Get("/forge/beads/{id}", forge.BeadDetailHandler())
					r.Post("/forge/beads/{id}/retry", forge.RetryBeadHandler(forgeDB))
					r.Post("/forge/beads/{id}/dismiss", forge.DismissBeadHandler(forgeDB))
					r.Post("/forge/beads/{id}/approve", forge.ApproveBeadHandler(forgeDB))
					r.Post("/forge/beads/{id}/force-smith", forge.ForceSmithHandler(forgeDB))
					r.Post("/forge/beads/{id}/warden-rerun", forge.WardenRerunHandler(forgeDB))
					r.Post("/forge/beads/{id}/run-now", forge.RunNowHandler(forgeDB))
					r.Post("/forge/beads/{id}/queue-dismiss", forge.QueueDismissHandler(forgeDB))
					r.Post("/forge/beads/{id}/labels", forge.AddLabelHandler())
					r.Delete("/forge/beads/{id}/labels/{label}", forge.RemoveLabelHandler())
					r.Post("/forge/beads/{id}/comment", forge.CommentHandler())
					r.Put("/forge/beads/{id}/priority", forge.UpdatePriorityHandler())
					r.Put("/forge/beads/{id}/status", forge.UpdateStatusHandler())
					r.Put("/forge/beads/{id}/assignee", forge.UpdateAssigneeHandler())
					r.Put("/forge/beads/{id}/labels", forge.SetLabelsHandler())
					r.Post("/forge/beads/{id}/close", forge.CloseBeadHandler())
					r.Post("/forge/workers/{id}/kill", forge.KillWorkerHandler(forgeDB))
					r.Post("/forge/action/refresh", forge.RefreshHandler())
					r.Post("/forge/restart", forge.RestartForgeHandler())
					r.Get("/forge/activity/stream", forge.ActivityStreamHandler(forgeDB))
					r.Get("/forge/workers/{id}/log", forge.WorkerLogHandler(forgeDB))
					r.Get("/forge/workers/{id}/log/parsed", forge.WorkerParsedLogHandler(forgeDB))
					r.Get("/forge/config", forge.GetConfigHandler())
					r.Put("/forge/config", forge.PutConfigHandler())
					r.Get("/forge/release/suggest", forge.SuggestHandler(nil))
					r.Post("/forge/release", forge.ReleaseHandler(nil))
				}
			})

			// Settings: event types list (requires auth — only needed on authenticated Settings page).
			r.Get("/settings/event-types", auth.EventTypesHandler())

			// User preferences.
			r.Get("/settings/preferences", auth.PreferencesGetHandler(db))
			r.Put("/settings/preferences", auth.PreferencesPutHandler(db))

			// Session management.
			r.Get("/settings/sessions", auth.SessionsListHandler(db))
			r.Post("/settings/sessions/revoke-others", auth.SignOutEverywhereHandler(db))
			r.Delete("/settings/sessions/{id}", auth.SessionRevokeHandler(db))

			// Self-service data export (JSON archive of the user's own data).
			r.Get("/settings/export", export.ExportHandler(db))

			// Account deletion.
			r.Delete("/settings/account", auth.DeleteAccountHandler(db))

			// Short links — gated by "links" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "links"))
				r.Get("/links", links.ListHandler(db))
				r.Post("/links", links.CreateHandler(db))
				r.Put("/links/{id}", links.UpdateHandler(db))
				r.Delete("/links/{id}", links.DeleteHandler(db))
			})

			// Webhook management — gated by "webhooks" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "webhooks"))
				r.Get("/webhooks", webhooks.ListEndpoints(db))
				r.Post("/webhooks", webhooks.CreateEndpoint(db))
				r.Delete("/webhooks/{endpointID}", webhooks.DeleteEndpoint(db))
				r.Get("/webhooks/{endpointID}/requests", webhooks.ListRequests(db))
				r.Delete("/webhooks/{endpointID}/requests", webhooks.ClearRequests(db))
				r.Get("/webhooks/{endpointID}/stream", webhooks.StreamRequests(db, webhookHub))
			})

			// Push notification subscriptions.
			r.Post("/push/subscribe", push.SubscribeHandler(db))
			r.Delete("/push/subscribe", push.UnsubscribeHandler(db))
			r.Get("/push/subscriptions", push.SubscriptionsListHandler(db))
			r.Delete("/push/subscriptions/{id}", push.DeleteSubscriptionByIDHandler(db))
			r.Post("/push/test", push.TestNotificationHandler(db, push.DefaultHTTPClient))

			// Budget — gated by "budget" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "budget"))
				r.Get("/budget/accounts", budget.AccountsListHandler(db))
				r.Post("/budget/accounts", budget.AccountsCreateHandler(db))
				r.Put("/budget/accounts/{id}", budget.AccountsUpdateHandler(db))
				r.Delete("/budget/accounts/{id}", budget.AccountsDeleteHandler(db))
				r.Get("/budget/categories", budget.CategoriesListHandler(db))
				r.Post("/budget/categories", budget.CategoriesCreateHandler(db))
				r.Put("/budget/categories/{id}", budget.CategoriesUpdateHandler(db))
				r.Delete("/budget/categories/{id}", budget.CategoriesDeleteHandler(db))
				r.Get("/budget/transactions", budget.TransactionsListHandler(db))
				r.Post("/budget/transactions", budget.TransactionsCreateHandler(db))
				r.Put("/budget/transactions/{id}", budget.TransactionsUpdateHandler(db))
				r.Delete("/budget/transactions/{id}", budget.TransactionsDeleteHandler(db))
				r.Post("/budget/transfers", budget.TransferHandler(db))
				r.Get("/budget/summary", budget.SummaryHandler(db))
				r.Get("/budget/limits", budget.LimitsGetHandler(db))
				r.Put("/budget/limits", budget.LimitsPutHandler(db))
				r.Post("/budget/import/csv", budget.CSVPreviewHandler(db))
				r.Post("/budget/import/csv/commit", budget.CSVCommitHandler(db))
				r.Get("/budget/trends", budget.TrendsHandler(db))
				r.Get("/budget/loans", budget.LoansListHandler(db))
				r.Post("/budget/loans", budget.LoansCreateHandler(db))
				r.Put("/budget/loans/{id}", budget.LoansUpdateHandler(db))
				r.Delete("/budget/loans/{id}", budget.LoansDeleteHandler(db))
				r.Get("/budget/loans/{id}/amortization", budget.LoansAmortizationHandler(db))
				r.Get("/budget/loans/{id}/rates", budget.LoanRateChangesListHandler(db))
				r.Post("/budget/loans/{id}/rates", budget.LoanRateChangesCreateHandler(db))
				r.Delete("/budget/loans/{id}/rates/{rateId}", budget.LoanRateChangesDeleteHandler(db))
				r.Get("/budget/credit/summary", budget.CreditCardSummaryHandler(db))
				r.Post("/credit-card/import/preview", creditcard.ImportPreviewHandler(db))
				r.Post("/credit-card/import/confirm", creditcard.ImportConfirmHandler(db))
				r.Get("/credit-card/groups", creditcard.GroupsListHandler(db))
				r.Post("/credit-card/groups", creditcard.GroupsCreateHandler(db))
				r.Put("/credit-card/groups/reorder", creditcard.GroupsReorderHandler(db))
				r.Put("/credit-card/groups/{id}", creditcard.GroupsUpdateHandler(db))
				r.Delete("/credit-card/groups/{id}", creditcard.GroupsDeleteHandler(db))
				r.Get("/credit-card/rules", creditcard.RulesListHandler(db))
				r.Post("/credit-card/rules", creditcard.RulesCreateHandler(db))
				r.Delete("/credit-card/rules/{id}", creditcard.RulesDeleteHandler(db))
				r.Get("/credit-card/transactions", creditcard.TransactionsListHandler(db))
				r.Delete("/credit-card/transactions/{id}", creditcard.TransactionDeleteHandler(db))
				r.Patch("/credit-card/transactions/{id}/defer", creditcard.TransactionDeferHandler(db))
				r.Post("/credit-card/transactions/bulk-assign", creditcard.TransactionsBulkAssignHandler(db))
				r.Post("/credit-card/transactions/reapply-rules", creditcard.ReapplyRulesHandler(db))
				r.Get("/credit-card/recurring-merchants", creditcard.RecurringMerchantsHandler(db))
				r.Get("/credit-card/monthly-history", creditcard.MonthlyHistoryHandler(db))
				r.Post("/credit-card/sync-variable", creditcard.SyncVariableBillHandler(db))
				r.Get("/credit-card/opening-balance", creditcard.OpeningBalanceGetHandler(db))
				r.Put("/credit-card/opening-balance", creditcard.OpeningBalancePutHandler(db))
				r.Get("/budget/upcoming", budget.UpcomingHandler(db))
				r.Get("/budget/regning", budget.RegningHandler(db))
				r.Get("/budget/recurring", budget.RecurringListHandler(db))
				r.Post("/budget/recurring", budget.RecurringCreateHandler(db))
				r.Post("/budget/recurring/generate", budget.RecurringGenerateHandler(db))
				r.Put("/budget/recurring/{id}", budget.RecurringUpdateHandler(db))
				r.Delete("/budget/recurring/{id}", budget.RecurringDeleteHandler(db))
				r.Get("/budget/variables", budget.VariableBillsListHandler(db))
				r.Post("/budget/variables", budget.VariableBillsCreateHandler(db))
				r.Put("/budget/variables/{id}", budget.VariableBillsUpdateHandler(db))
				r.Delete("/budget/variables/{id}", budget.VariableBillsDeleteHandler(db))
				r.Put("/budget/variables/{id}/entries", budget.VariableBillsSetEntriesHandler(db))
				r.Post("/budget/variables/{id}/copy", budget.VariableBillsCopyEntriesHandler(db))
			})

			// Notes — gated by "notes" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "notes"))
				r.Get("/notes", notes.ListHandler(db))
				r.Post("/notes", notes.CreateHandler(db))
				r.Get("/notes/tags", notes.TagsHandler(db))
				r.Get("/notes/{id}", notes.GetHandler(db))
				r.Put("/notes/{id}", notes.UpdateHandler(db))
				r.Delete("/notes/{id}", notes.DeleteHandler(db))
			})

			// Pokémon Collection — gated by "pokemon" feature (routes in pokemon.RegisterRoutes).
			pokemon.RegisterRoutes(r, db)

			// Tasks — gated by "tasks" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "tasks"))
				r.Get("/tasks", tasks.ListHandler(db))
				r.Post("/tasks", tasks.CreateHandler(db))
				r.Patch("/tasks/{id}", tasks.UpdateHandler(db))
				r.Delete("/tasks/{id}", tasks.DeleteHandler(db))
				r.Get("/tasks/{id}/notes", tasks.ListNotesHandler(db))
				r.Post("/tasks/{id}/notes", tasks.AddNoteHandler(db))
				r.Delete("/tasks/{id}/notes/{note_id}", tasks.DeleteNoteHandler(db))
			})

			// Calendar — Google Calendar integration, gated by "calendar" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "calendar"))
				r.Get("/calendar/events", calendar.EventsHandler(db, calendarClient))
				r.Get("/calendar/calendars", calendar.CalendarsHandler(db, calendarClient))
				r.Put("/calendar/settings", calendar.SettingsHandler(db))
				r.Post("/calendar/sync", calendar.SyncHandler(db, calendarClient))
			})

			// Vault — encrypted file storage, gated by "vault" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "vault"))
				r.Get("/vault/files", vault.ListHandler(db))
				r.Post("/vault/files", vault.UploadHandler(db))
				r.Get("/vault/files/{id}", vault.GetHandler(db))
				r.Put("/vault/files/{id}", vault.UpdateHandler(db))
				r.Delete("/vault/files/{id}", vault.DeleteHandler(db))
				r.Get("/vault/files/{id}/download", vault.DownloadHandler(db))
				r.Get("/vault/files/{id}/preview", vault.PreviewHandler(db))
				r.Get("/vault/folders", vault.FoldersHandler(db))
				r.Get("/vault/tags", vault.TagsHandler(db))
			})

			// Lactate tests — gated by "lactate" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "lactate"))
				r.Get("/lactate/tests", lactate.ListHandler(db))
				r.Post("/lactate/tests", lactate.CreateHandler(db))
				r.Get("/lactate/tests/{id}", lactate.GetHandler(db))
				r.Put("/lactate/tests/{id}", lactate.UpdateHandler(db))
				r.Delete("/lactate/tests/{id}", lactate.DeleteHandler(db))
				r.Get("/lactate/tests/{id}/thresholds", lactate.ThresholdsHandler(db))
				r.Get("/lactate/tests/{id}/analysis", lactate.AnalysisHandler(db))
				r.Get("/lactate/analyses", lactate.AnalysesHandler(db))
				r.Post("/lactate/calculate", lactate.CalculateHandler())
				r.Post("/lactate/tests/preview-from-workout", lactate.PreviewFromWorkoutHandler(db))
				r.Post("/lactate/tests/from-workout", lactate.ImportFromWorkoutHandler(db))
			})

			// Dashboard.
			r.Get("/dashboard/activity", dashboard.ActivityHandler(db))

			// Training / workouts — gated by "training" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "training"))
				r.Get("/training/workouts", training.ListHandler(db))
				r.Get("/training/workouts/latest", training.LatestHandler(db))
				r.Get("/training/tags", training.TagsHandler(db))
				r.Get("/training/events", training.StreamHandler(training.DefaultHub()))
				r.Get("/training/workouts/{id}", training.GetHandler(db))
				r.Put("/training/workouts/{id}", training.UpdateHandler(db))
				r.Delete("/training/workouts/{id}", training.DeleteHandler(db))
				r.Get("/training/workouts/{id}/similar", training.SimilarHandler(db))
				r.Get("/training/workouts/{id}/zones", training.ZonesHandler(db))
				r.Get("/training/workouts/{id}/context", training.GetWorkoutContextHandler(db))
				r.Put("/training/workouts/{id}/context", training.PutWorkoutContextHandler(db))
				r.Get("/training/summary", training.SummaryHandler(db))
				r.Get("/training/progression", training.ProgressionHandler(db))
				r.Get("/training/compare", training.CompareHandler(db))
				r.Get("/training/acr-trend", training.ACRTrendHandler(db))
				r.Post("/training/metrics/backfill", training.MetricsBackfillHandler(db))
				r.Get("/training/load", training.GetTrainingLoadHandler(db))
				r.Get("/training/vo2max", training.GetVO2maxHandler(db))
				r.Get("/training/predictions", training.GetRacePredictionsHandler(db))

				// Claude AI analysis endpoints — additionally gated by "claude_ai" feature.
				r.Group(func(r chi.Router) {
					r.Use(auth.RequireFeature(db, "claude_ai"))
					r.Post("/training/predictions/refresh", training.RefreshRacePredictionsHandler(db))
					r.Post("/training/workouts/{id}/analyze", training.AnalyzeHandler(db))
					r.Get("/training/workouts/{id}/analysis", training.GetAnalysisHandler(db))
					r.Delete("/training/workouts/{id}/analysis", training.DeleteAnalysisHandler(db))
					r.Get("/training/workouts/{id}/insights", training.GetCachedInsightsHandler(db))
					r.Post("/training/workouts/{id}/insights", training.InsightsHandler(db))
					r.Post("/training/compare/analyze", training.CompareAnalyzeHandler(db))
					r.Get("/training/compare/analyses", training.ListComparisonAnalysesHandler(db))
					r.Get("/training/compare/analyses/{id}", training.GetComparisonAnalysisHandler(db))
					r.Delete("/training/compare/analyses/{id}", training.DeleteComparisonAnalysisHandler(db))
					r.Post("/training/summary/analyze", training.AnalyzeTrainingSummaryHandler(db))
				})
			})

			// Stride — AI running coach, gated by "stride" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "stride"))
				r.Get("/stride/races", stride.ListRacesHandler(db))
				r.Post("/stride/races", stride.CreateRaceHandler(db))
				r.Get("/stride/races/{id}", stride.GetRaceHandler(db))
				r.Put("/stride/races/{id}", stride.UpdateRaceHandler(db))
				r.Delete("/stride/races/{id}", stride.DeleteRaceHandler(db))
				r.Get("/stride/notes", stride.ListNotesHandler(db))
				r.Post("/stride/notes", stride.CreateNoteHandler(db))
				r.Patch("/stride/notes/{id}", stride.UpdateNoteHandler(db))
				r.Delete("/stride/notes/{id}", stride.DeleteNoteHandler(db))
				r.Get("/stride/plans", stride.ListPlansHandler(db))
				r.Get("/stride/plans/current", stride.GetCurrentPlanHandler(db))
				r.Post("/stride/plans/generate", stride.GeneratePlanHandler(db))
				r.Get("/stride/plans/{id}", stride.GetPlanHandler(db))
				r.Get("/stride/plans/{planId}/chat", stride.StrideChatListHandler(db))
				r.Post("/stride/plans/{planId}/chat", stride.StrideChatSendHandler(db))
				r.Post("/stride/plans/{planId}/chat/reset", stride.StrideChatResetHandler(db))
				r.Get("/stride/evaluations", stride.ListEvaluationsHandler(db))
				r.Get("/stride/evaluations/{id}/messages", stride.EvalMessagesListHandler(db))
				r.Post("/stride/evaluations/{id}/messages", stride.EvalMessagesSendHandler(db))
				r.Post("/stride/evaluate", stride.TriggerEvaluationHandler(db))
				r.Post("/stride/days/{date}/reevaluate", stride.ReEvaluateDayHandler(db))
				r.Get("/stride/macro/current", stride.GetCurrentMacroPlanHandler(db))
				r.Post("/stride/macro/generate", stride.GenerateMacroPlanHandler(db))
				r.Post("/stride/macro/extend", stride.ExtendMacroPlanHandler(db))
				r.Get("/stride/macro/{id}", stride.GetMacroPlanHandler(db))
				r.Get("/stride/history", stride.PlanHistoryHandler(db))
				r.Get("/stride/workouts", stride.ListWorkoutsHandler(db))
				r.Post("/stride/workouts", stride.CreateWorkoutHandler(db))
				r.Put("/stride/workouts/{id}", stride.UpdateWorkoutHandler(db))
				r.Delete("/stride/workouts/{id}", stride.DeleteWorkoutHandler(db))
				r.Post("/stride/workouts/generate", stride.GenerateWorkoutHandler(db))
			})

			// Claude CLI test — gated by "claude_ai" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "claude_ai"))
				r.Post("/settings/claude-test", training.ClaudeTestHandler(db))
			})

			// Chat — gated by "chat" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "chat"))
				r.Get("/chat/conversations", chat.ListHandler(db))
				r.Post("/chat/conversations", chat.CreateHandler(db))
				r.Get("/chat/conversations/{id}", chat.GetHandler(db))
				r.Delete("/chat/conversations/{id}", chat.DeleteHandler(db))
				r.Put("/chat/conversations/{id}", chat.RenameHandler(db))
				r.Post("/chat/conversations/{id}/messages", chat.SendMessageHandler(db))
				r.Post("/chat/conversations/{id}/messages/stream", chat.StreamMessageHandler(db))
				r.Delete("/chat/conversations/{id}/messages/{messageID}", chat.TruncateHandler(db))
			})

			// Family Chat — gated by "family_chat" feature (Hytte-56j7).
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "family_chat"))
				r.Get("/familychat/conversations", familychat.ListConversationsHandler(db))
				r.Post("/familychat/conversations", familychat.CreateConversationHandler(db))
				r.Get("/familychat/conversations/{id}", familychat.GetConversationHandler(db))
				r.Delete("/familychat/conversations/{id}", familychat.DeleteConversationHandler(db))
				r.Get("/familychat/conversations/{id}/messages", familychat.ListMessagesHandler(db))
				r.Post("/familychat/conversations/{id}/messages", familychat.PostMessageHandler(db))
				r.Patch("/familychat/conversations/{id}/messages/{messageID}", familychat.EditMessageHandler(db))
				r.Delete("/familychat/conversations/{id}/messages/{messageID}", familychat.DeleteMessageHandler(db))
				r.Post("/familychat/conversations/{id}/messages/{messageID}/reactions", familychat.AddReactionHandler(db))
				r.Delete("/familychat/conversations/{id}/messages/{messageID}/reactions", familychat.RemoveReactionHandler(db))
				r.Post("/familychat/conversations/{id}/read", familychat.MarkReadHandler(db))
				// Ephemeral typing signal (Hytte-m9aq). Publishes a "typing"
				// event over the hub for live subscribers; nothing is persisted.
				r.Post("/familychat/conversations/{id}/typing", familychat.TypingHandler(db))
				r.Get("/familychat/conversations/{id}/stream", familychat.StreamHandlerWithDB(db))
				r.Post("/familychat/conversations/{id}/upload", familychat.UploadAttachmentHandler(db))
				r.Get("/familychat/conversations/{id}/attachments/{message_id}", familychat.GetAttachmentHandler(db))
				// WebRTC call signalling relay (Hytte-tjii). The hub never persists
				// SDP / ICE — only the call envelope (initiator + status) is stored
				// so missed-call history can be rendered.
				r.Post("/familychat/conversations/{id}/calls/{call_id}/offer", familychat.CallOfferHandler(db))
				r.Post("/familychat/conversations/{id}/calls/{call_id}/answer", familychat.CallAnswerHandler(db))
				r.Post("/familychat/conversations/{id}/calls/{call_id}/ice", familychat.CallICEHandler(db))
				r.Post("/familychat/conversations/{id}/calls/{call_id}/end", familychat.CallEndHandler(db))
				// Group-call (3+ member) mesh signalling (Hytte-70qf). join records
				// the caller as a participant and returns the existing peers to dial;
				// leave tears their single connection down. offer/answer/ice above are
				// reused with a to_user_id to address each pairwise leg of the mesh.
				r.Post("/familychat/conversations/{id}/calls/{call_id}/join", familychat.CallJoinHandler(db))
				r.Post("/familychat/conversations/{id}/calls/{call_id}/leave", familychat.CallLeaveHandler(db))
				// STUN/TURN ICE config endpoint (Hytte-n3f6). Mints short-lived
				// coturn credentials per request when WEBRTC_TURN_SHARED_SECRET
				// is set, falls back to static creds, then to STUN-only.
				r.Get("/familychat/turn", familychat.TurnConfigHandler())
			})

			// Kids Stars: family management — gated by "kids_stars" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "kids_stars"))
				r.Get("/family/status", family.StatusHandler(db))
				r.Get("/family/my-family", family.MyFamilyHandler(db))
				r.Get("/family/children", family.ListChildrenHandler(db))
				r.Put("/family/children/{id}", family.UpdateChildHandler(db))
				r.Delete("/family/children/{id}", family.UnlinkChildHandler(db))
				r.Get("/family/children/{id}/stats", family.ChildStatsHandler(db))
				r.Get("/family/children/{id}/workouts", family.ChildWorkoutsHandler(db))
				r.Get("/family/children/{id}/workouts/summary", family.ChildWorkoutsSummaryHandler(db))
				r.Get("/family/children/{id}/settings", stars.GetChildSettingsHandler(db))
				r.Put("/family/children/{id}/settings", stars.PutChildSettingsHandler(db))
				r.Post("/family/invite", family.GenerateInviteHandler(db))
				r.Post("/family/invite/accept", family.AcceptInviteHandler(db))
				// Reward management (parent-facing).
				r.Get("/family/rewards", family.ListRewardsHandler(db))
				r.Post("/family/rewards", family.CreateRewardHandler(db))
				r.Put("/family/rewards/{id}", family.UpdateRewardHandler(db))
				r.Delete("/family/rewards/{id}", family.DeleteRewardHandler(db))
				// Claim management (parent-facing).
				r.Get("/family/claims", family.ListClaimsHandler(db))
				r.Put("/family/claims/{id}", family.ResolveClaimHandler(db))
				// Challenge management (parent-facing).
				r.Get("/family/challenges", family.ListChallengesHandler(db))
				r.Post("/family/challenges", family.CreateChallengeHandler(db))
				r.Put("/family/challenges/{id}", family.UpdateChallengeHandler(db))
				r.Delete("/family/challenges/{id}", family.DeleteChallengeHandler(db))
				r.Get("/family/challenges/participants", family.ListAllChallengeParticipantsHandler(db))
				r.Get("/family/challenges/{id}/participants", family.ListChallengeParticipantsHandler(db))
				r.Post("/family/challenges/{id}/participants", family.AddParticipantHandler(db))
				r.Delete("/family/challenges/{id}/participants/{childId}", family.RemoveParticipantHandler(db))
			})

			// Stars balance and transaction history — gated by "kids_stars" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "kids_stars"))
				r.Get("/stars/balance", stars.BalanceHandler(db))
				r.Get("/stars/transactions", stars.TransactionsHandler(db))
				r.Get("/stars/streaks", stars.StreaksHandler(db))
				r.Get("/stars/badges", stars.BadgesHandler(db))
				r.Get("/stars/badges/available", stars.AvailableBadgesHandler(db))
				r.Get("/stars/weekly-bonus-summary", stars.WeeklyBonusSummaryHandler(db))
				r.Get("/stars/leaderboard", stars.LeaderboardHandler(db))
				// Rewards and claims (kid-facing).
				r.Get("/stars/rewards", stars.KidRewardsHandler(db))
				r.Post("/stars/rewards/{id}/claim", stars.ClaimRewardHandler(db))
				r.Get("/stars/claims", stars.KidClaimsHandler(db))
				// Challenges (kid-facing).
				r.Get("/stars/challenges", stars.KidChallengesHandler(db))
				// Story journey.
				r.Get("/stars/journey", stars.GetJourneyHandler(db))
				r.Put("/stars/journey/theme", stars.ChangeThemeHandler(db))
				// Star Bank (savings account).
				r.Get("/stars/savings", stars.GetSavingsHandler(db))
				r.Post("/stars/savings/deposit", stars.DepositSavingsHandler(db))
				r.Post("/stars/savings/withdraw", stars.WithdrawSavingsHandler(db))
				// Workout Bingo.
				r.Get("/stars/bingo", stars.BingoHandler(db))
				// Beat My Parent distance challenge.
				r.Get("/stars/beat-parent", stars.BeatMyParentHandler(db))
			})

			// Kids Allowance: chore management and earnings — gated by "kids_allowance" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "kids_allowance"))
				// Parent: chore management.
				r.Get("/allowance/chores", allowance.ListChoresHandler(db))
				r.Post("/allowance/chores", allowance.CreateChoreHandler(db))
				r.Put("/allowance/chores/{id}", allowance.UpdateChoreHandler(db))
				r.Delete("/allowance/chores/{id}", allowance.DeactivateChoreHandler(db))
				// Parent: approval flow.
				r.Get("/allowance/pending", allowance.ListPendingHandler(db))
				r.Post("/allowance/approve/batch", allowance.BatchApproveCompletionsHandler(db))
				r.Post("/allowance/reject/batch", allowance.BatchRejectCompletionsHandler(db))
				r.Post("/allowance/unapprove/batch", allowance.BatchUnapproveCompletionsHandler(db))
				r.Post("/allowance/approve/{id}", allowance.ApproveCompletionHandler(db))
				r.Post("/allowance/reject/{id}", allowance.RejectCompletionHandler(db))
				r.Post("/allowance/unapprove/{id}", allowance.UnapproveCompletionHandler(db))
				r.Post("/allowance/quality-bonus/{id}", allowance.QualityBonusHandler(db))
				// Parent: record completions on behalf of children.
				r.Post("/allowance/chores/{id}/record", allowance.RecordCompletionHandler(db))
				// Parent: extra tasks.
				r.Get("/allowance/extras", allowance.ListExtrasHandler(db))
				r.Post("/allowance/extras", allowance.CreateExtraHandler(db))
				r.Post("/allowance/extras/{id}/approve", allowance.ApproveExtraHandler(db))
				// Parent: payouts.
				r.Get("/allowance/payouts", allowance.ListPayoutsHandler(db))
				r.Post("/allowance/payouts/{id}/paid", allowance.MarkPaidHandler(db))
				// Parent: bonus rules.
				r.Get("/allowance/bonuses", allowance.ListBonusRulesHandler(db))
				r.Put("/allowance/bonuses", allowance.UpdateBonusRulesHandler(db))
				// Parent: per-child settings.
				r.Get("/allowance/children/{id}/settings", allowance.GetChildSettingsHandler(db))
				r.Put("/allowance/children/{id}/settings", allowance.UpdateChildSettingsHandler(db))
				// Parent: per-child savings goals.
				r.Get("/allowance/children/{id}/goals", allowance.ListChildGoalsHandler(db))
				r.Post("/allowance/children/{id}/goals", allowance.CreateChildGoalHandler(db))
				r.Put("/allowance/children/{id}/goals/{goalId}", allowance.UpdateChildGoalHandler(db))
				r.Delete("/allowance/children/{id}/goals/{goalId}", allowance.DeleteChildGoalHandler(db))
				// Kid: sibling identity for team-chore UI (child_id, nickname, avatar_emoji only).
				r.Get("/allowance/my/siblings", allowance.MySiblingsHandler(db))
				// Kid: chores and completions.
				r.Get("/allowance/my/chores", allowance.MyChoresHandler(db))
				r.Post("/allowance/my/complete/{id}", allowance.CompleteChoreHandler(db))
				r.Post("/allowance/my/team-start/{chore_id}", allowance.TeamStartHandler(db))
				r.Post("/allowance/my/team-join/{completion_id}", allowance.TeamJoinHandler(db))
				r.Post("/allowance/my/team-cancel/{completion_id}", allowance.TeamCancelHandler(db))
				// Kid: extras.
				r.Get("/allowance/my/extras", allowance.MyExtrasHandler(db))
				r.Post("/allowance/my/claim-extra/{id}", allowance.ClaimExtraHandler(db))
				r.Post("/allowance/my/complete-extra/{id}", allowance.CompleteExtraHandler(db))
				// Kid: earnings.
				r.Get("/allowance/my/earnings", allowance.MyEarningsHandler(db))
				r.Get("/allowance/my/history", allowance.MyHistoryHandler(db))
				// Kid: bingo card.
				r.Get("/allowance/my/bingo", allowance.MyBingoHandler(db))
				// Kid: savings goals.
				r.Get("/allowance/my/goals", allowance.MyGoalsHandler(db))
				r.Post("/allowance/my/goals", allowance.CreateMyGoalHandler(db))
				r.Put("/allowance/my/goals/{id}", allowance.UpdateMyGoalHandler(db))
				// Photo serving (accessible to the child who uploaded and the parent).
				r.Get("/allowance/photos/{completion_id}", allowance.ServePhotoHandler(db))
			})

			// Homework helper — gated by "homework" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "homework"))
				// Student-facing: child accesses their own homework data.
				r.Group(func(r chi.Router) {
					r.Use(family.RequireChild(db))
					r.Get("/homework/profile", homework.HandleMyProfile(db))
					r.Put("/homework/profile", homework.HandleUpdateMyProfile(db))
					r.Get("/homework/conversations", homework.HandleMyConversations(db))
					r.Post("/homework/conversations", homework.HandleNewMyConversation(db))
					r.Get("/homework/conversations/{id}", homework.HandleGetMyConversation(db))
					r.Patch("/homework/conversations/{id}", homework.HandleRenameMyConversation(db))
					r.Delete("/homework/conversations/{id}", homework.HandleDeleteMyConversation(db))
					r.Post("/homework/conversations/{id}/messages", homework.HandleSendMyMessage(db))
				})
				// Parent-facing: these handlers enforce the parent↔child link.
				r.Group(func(r chi.Router) {
					r.Use(family.RequireParent(db))
					r.Get("/homework/children/{childId}/profile", homework.HandleGetProfile(db))
					r.Put("/homework/children/{childId}/profile", homework.HandleUpdateProfile(db))
					r.Get("/homework/children/{childId}/conversations", homework.HandleListConversations(db))
					r.Post("/homework/children/{childId}/conversations", homework.HandleNewConversation(db))
					r.Get("/homework/children/{childId}/conversations/{id}", homework.HandleGetConversation(db))
					r.Post("/homework/children/{childId}/conversations/{id}/messages", homework.HandleSendMessage(db))
				})
				// Parent/admin: review handler supports explicit admin access.
				r.Group(func(r chi.Router) {
					r.Use(family.RequireParentOrAdmin(db))
					r.Get("/homework/children/{childId}/review", homework.HandleParentReview(db))
				})
			})

			// Regnemester math game — gated by "regnemester" feature (Hytte-rh4h).
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "regnemester"))
				r.Post("/math/sessions", mathgame.StartSessionHandler(db))
				r.Post("/math/sessions/{id}/attempts", mathgame.RecordAttemptHandler(db))
				r.Post("/math/sessions/{id}/finish", mathgame.FinishSessionHandler(db))
				r.Get("/math/stats", mathgame.StatsHandler(db))
				r.Get("/math/marathon/best", mathgame.MarathonBestHandler(db))
				r.Get("/math/blitz/best", mathgame.BlitzBestHandler(db))
				r.Get("/math/leaderboard", mathgame.LeaderboardHandler(db))
				r.Get("/math/achievements", mathgame.AchievementsHandler(db))
			})

			// Transit departures — gated by "transit" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "transit"))
				r.Get("/transit/departures", transit.DeparturesHandler(db, transitSvc))
				r.Get("/transit/search", transit.SearchHandler(transitSvc))
				r.Get("/transit/settings", transit.SettingsGetHandler(db))
				r.Put("/transit/settings", transit.SettingsPutHandler(db))
			})

			// News aggregator — gated by "news" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "news"))
				r.Get("/news/articles", newsSvc.ArticlesHandler(db))
				r.Post("/news/read", newsSvc.MarkReadHandler(db))
				r.Post("/news/feedback", newsSvc.FeedbackHandler(db))
				r.Get("/news/saved", newsSvc.SavedListHandler(db))
				r.Post("/news/saved", newsSvc.SavedToggleHandler(db))
				r.Get("/news/settings", news.SettingsGetHandler(db))
				r.Put("/news/settings", news.SettingsPutHandler(db))
			})

			// Netatmo weather station — gated by "netatmo" feature.
			// Returns 404 when disabled so the endpoints are hidden from users
			// who do not have the feature enabled.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeatureOrNotFound(db, "netatmo"))
				r.Get("/netatmo/current", netatmo.CurrentHandler(netatmoClient, db))
				r.Get("/netatmo/history", netatmo.HistoryHandler(netatmoClient, db))
			})

			// Netatmo OAuth management — admin only.
			// Allows the admin to connect and disconnect the shared Netatmo account.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireAdmin())
				r.Get("/netatmo/auth/login", netatmo.OAuthLoginHandler(netatmoOAuth))
				r.Get("/netatmo/callback", netatmo.OAuthCallbackHandler(netatmoOAuth, db))
				r.Get("/netatmo/status", netatmo.OAuthStatusHandler(db))
				r.Delete("/netatmo/token", netatmo.OAuthDisconnectHandler(db))
			})

			// Work hours tracking — gated by "work_hours" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "work_hours"))
				r.Get("/workhours/day", workhours.DayGetHandler(db))
				r.Put("/workhours/day", workhours.DayPutHandler(db))
				r.Delete("/workhours/day", workhours.DayDeleteHandler(db))
				r.Post("/workhours/day/session", workhours.SessionAddHandler(db))
				r.Put("/workhours/day/session/{id}", workhours.SessionUpdateHandler(db))
				r.Delete("/workhours/day/session/{id}", workhours.SessionDeleteHandler(db))
				r.Post("/workhours/day/deduction", workhours.DeductionAddHandler(db))
				r.Delete("/workhours/day/deduction/{id}", workhours.DeductionDeleteHandler(db))
				r.Get("/workhours/presets", workhours.PresetsListHandler(db))
				r.Post("/workhours/presets", workhours.PresetCreateHandler(db))
				r.Put("/workhours/presets/{id}", workhours.PresetUpdateHandler(db))
				r.Delete("/workhours/presets/{id}", workhours.PresetDeleteHandler(db))
				r.Get("/workhours/summary/week", workhours.WeekSummaryHandler(db))
				r.Get("/workhours/summary/month", workhours.MonthSummaryHandler(db))
				r.Get("/workhours/flex", workhours.FlexPoolHandler(db))
				r.Post("/workhours/flex/reset", workhours.FlexResetHandler(db))
				r.Post("/workhours/flex/redeem", workhours.FlexRedeemHandler(db))
				r.Get("/workhours/leave", workhours.LeaveDayListHandler(db))
				r.Put("/workhours/leave", workhours.LeaveDayPutHandler(db))
				r.Delete("/workhours/leave", workhours.LeaveDayDeleteHandler(db))
				r.Get("/workhours/leave/balance", workhours.LeaveBalanceHandler(db))
				r.Post("/workhours/punch-in", workhours.PunchInHandler(db))
				r.Put("/workhours/punch/edit", workhours.PunchEditHandler(db))
				r.Get("/workhours/punch-session", workhours.GetPunchSessionHandler(db))
				r.Delete("/workhours/punch-session", workhours.DeletePunchSessionHandler(db))
				r.Post("/workhours/punch-out", workhours.PunchOutHandler(db))
			})

			// Salary estimator — gated by "salary" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "salary"))
				r.Get("/salary/config", salary.ConfigGetHandler(db))
				r.Put("/salary/config", salary.ConfigPutHandler(db))
				r.Get("/salary/estimate/current", salary.EstimateCurrentHandler(db))
				r.Get("/salary/estimate/month", salary.EstimateMonthHandler(db))
				r.Get("/salary/estimate/year", salary.EstimateYearHandler(db))
				r.Get("/salary/absence-cost", salary.AbsenceCostHandler(db))
				r.Get("/salary/records", salary.RecordsGetHandler(db))
				r.Put("/salary/records/{month}", salary.RecordsPutHandler(db))
				r.Post("/salary/records/{month}/confirm", salary.RecordsConfirmHandler(db))
				r.Post("/salary/records/{month}/sync-budget", salary.SyncBudgetHandler(db))
				r.Get("/salary/tax-table", salary.TaxTableGetHandler(db))
				r.Put("/salary/tax-table", salary.TaxTablePutHandler(db))
				r.Get("/salary/tax-table/defaults", salary.TaxTableDefaultsHandler())
				r.Get("/salary/trekktabell", salary.TrekktabellGetHandler(db))
				r.Put("/salary/trekktabell", salary.TrekktabellPutHandler(db))
				r.Get("/salary/trekktabell/defaults", salary.TrekktabellDefaultsHandler())
				r.Get("/salary/trekktabell-assignments", salary.TrekktabellAssignmentsListHandler(db))
				r.Put("/salary/trekktabell-assignments", salary.TrekktabellAssignmentsPutHandler(db))
				r.Delete("/salary/trekktabell-assignments/{effective_from}", salary.TrekktabellAssignmentsDeleteHandler(db))
				r.With(auth.RequireAdmin()).Post("/salary/trekktabell-data/import", salary.TrekktabellDataImportHandler(db))
				r.Get("/salary/vacation", salary.VacationHandler(db))
			})

			// Wordfeud — gated by "wordfeud" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "wordfeud"))
				r.Get("/wordfeud/games", wordfeud.GamesHandler(db, wfClient))
				r.Get("/wordfeud/games/{id}", wordfeud.GameHandler(db, wfClient, wfCache))
				// Playing: preview a placement, then play, pass, swap or resign.
				r.Post("/wordfeud/games/{id}/preview", wordfeud.PreviewMoveHandler(db, wfClient, wfCache, wfDict))
				r.Post("/wordfeud/games/{id}/move", wordfeud.PlayMoveHandler(db, wfClient, wfCache, wfDict))
				r.Post("/wordfeud/games/{id}/pass", wordfeud.PassHandler(db, wfClient, wfCache))
				r.Post("/wordfeud/games/{id}/swap", wordfeud.SwapHandler(db, wfClient, wfCache))
				r.Post("/wordfeud/games/{id}/resign", wordfeud.ResignHandler(db, wfClient, wfCache))
				r.Post("/wordfeud/find", wordfeud.FindHandler(wfDict))
				r.Post("/wordfeud/search", wordfeud.SearchHandler(wfDict))
				r.Post("/wordfeud/validate", wordfeud.ValidateHandler(wfDict))
				r.Get("/wordfeud/tiles", wordfeud.TilesHandler())
				r.Post("/wordfeud/solve", wordfeud.SolveHandler(wfDict))

				// Local game tracking (Hytte-06rd).
				r.Get("/wordfeud/local-games", wordfeud.ListLocalGamesHandler(db))
				r.Post("/wordfeud/local-games", wordfeud.CreateLocalGameHandler(db))
				r.Get("/wordfeud/local-games/{id}", wordfeud.GetLocalGameHandler(db))
				r.Put("/wordfeud/local-games/{id}", wordfeud.UpdateLocalGameHandler(db))
				r.Delete("/wordfeud/local-games/{id}", wordfeud.DeleteLocalGameHandler(db))
				r.Post("/wordfeud/local-games/{id}/moves", wordfeud.RecordMoveHandler(db))
				r.Post("/wordfeud/local-games/{id}/undo", wordfeud.UndoMoveHandler(db))

				// League of Honour: group, invites and result posting.
				r.Get("/wordfeud/league", wordfeud.LeagueHandler(wfLeague))
				r.Put("/wordfeud/league/config", wordfeud.LeagueConfigHandler(wfLeague))
				r.Post("/wordfeud/league/invite", wordfeud.LeagueInviteHandler(wfLeague))
				r.Post("/wordfeud/league/report", wordfeud.LeagueReportHandler(wfLeague))
			})

			// Wordfeud settings — admin only.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireAdmin())
				r.Post("/wordfeud/login", wordfeud.LoginHandler(db, wfClient))
				r.Post("/wordfeud/connect", wordfeud.ConnectHandler(db, wfClient))
				r.Delete("/wordfeud/disconnect", wordfeud.DisconnectHandler(db))
				r.Get("/wordfeud/status", wordfeud.StatusHandler(db))
			})

			// Sky Watch — gated by "skywatch" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "skywatch"))
				r.Get("/skywatch/now", skywatch.NowHandler())
				r.Get("/skywatch/moon", skywatch.MoonCalendarHandler())
				auroraSvc := skywatch.NewAuroraService()
				r.Get("/skywatch/aurora", auroraSvc.AuroraHandler())
			})

			// Grocery list — gated by "grocery" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "grocery"))
				r.Get("/grocery/items", grocery.HandleList(db))
				r.Get("/grocery/events", grocery.HandleEvents(db))
				r.Post("/grocery/items", grocery.HandleAdd(db))
				r.Patch("/grocery/items/{id}/check", grocery.HandleCheck(db))
				r.Patch("/grocery/items/{id}/reorder", grocery.HandleReorder(db))
				r.Delete("/grocery/completed", grocery.HandleClearCompleted(db))
				r.Post("/grocery/translate", grocery.HandleTranslate(db))
			})

			// Kids' wardrobe — gated by "wardrobe" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "wardrobe"))
				r.Get("/wardrobe/kids", wardrobe.HandleListKids(db))
				r.Post("/wardrobe/kids", wardrobe.HandleAddKid(db))
				r.Patch("/wardrobe/kids/{id}", wardrobe.HandleUpdateKid(db))
				r.Delete("/wardrobe/kids/{id}", wardrobe.HandleDeleteKid(db))
				r.Get("/wardrobe/kids/{id}/measurements", wardrobe.HandleListMeasurements(db))
				r.Post("/wardrobe/kids/{id}/measurements", wardrobe.HandleAddMeasurement(db))
				r.Delete("/wardrobe/measurements/{id}", wardrobe.HandleDeleteMeasurement(db))
				r.Get("/wardrobe/categories", wardrobe.HandleListCategories(db))
				r.Post("/wardrobe/categories", wardrobe.HandleAddCategory(db))
				r.Patch("/wardrobe/categories/{id}", wardrobe.HandleUpdateCategory(db))
				r.Delete("/wardrobe/categories/{id}", wardrobe.HandleDeleteCategory(db))
				r.Get("/wardrobe/items", wardrobe.HandleListItems(db))
				r.Post("/wardrobe/items", wardrobe.HandleAddItem(db))
				r.Patch("/wardrobe/items/{id}", wardrobe.HandleUpdateItem(db))
				r.Delete("/wardrobe/items/{id}", wardrobe.HandleDeleteItem(db))
				r.Get("/wardrobe/needs", wardrobe.HandleNeeds(db))
			})

			// Grocery offers — gated by "offers" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "offers"))
				r.Get("/offers", offers.HandleList(db))
				r.Post("/offers/watchlist", offers.HandleAddWatch(db))
				r.Delete("/offers/watchlist/{id}", offers.HandleDeleteWatch(db))
				r.With(auth.RequireAdmin()).Post("/offers/refresh", offers.HandleRefresh(db))
			})

			// Dommedag — weekday-of-a-date trainer (part of Regnemester's
			// page), gated by its own "dommedag" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "dommedag"))
				doomsday.RegisterRoutes(r, db)
			})

			// Gangesprint — mental multiplication of two-digit numbers (part of
			// Regnemester's page), gated by its own "gangesprint" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "gangesprint"))
				multiply.RegisterRoutes(r, db)
			})

			// Verksted — codename for the Christmas presents planner, gated by
			// its own "verksted" feature so it stays out of the kids' menus.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "verksted"))
				verksted.RegisterRoutes(r, db)
			})

			// Trips — gated by "trips" feature. Access per trip: owner and
			// travelling members edit; family sharing lets others view.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "trips"))
				r.Get("/trips", trips.HandleList(db))
				r.Post("/trips", trips.HandleCreate(db))
				r.Get("/trips/{id}", trips.HandleGet(db))
				r.Put("/trips/{id}", trips.HandleUpdate(db))
				r.Delete("/trips/{id}", trips.HandleDelete(db))
				r.Post("/trips/{id}/checklists", trips.HandleAddChecklist(db))
				r.Delete("/trips/checklists/{id}", trips.HandleDeleteChecklist(db))
				r.Post("/trips/checklists/{id}/items", trips.HandleAddItem(db))
				r.Put("/trips/items/{id}", trips.HandleUpdateItem(db))
				r.Post("/trips/items/{id}/done", trips.HandleToggleItem(db))
				r.Delete("/trips/items/{id}", trips.HandleDeleteItem(db))
				r.Get("/trips/{id}/candidates", trips.HandleCandidates(db))
				r.Get("/trips/{id}/chat", trips.HandleListChat(db))
				r.Post("/trips/{id}/chat", trips.HandleAskChat(db))
				r.Delete("/trips/{id}/chat", trips.HandleClearChat(db))
				r.Get("/trips/{id}/chat/images/{imageID}", trips.HandleChatImage(db))
				r.Get("/trips/assistant/notes", trips.HandleListNotes(db))
				r.Delete("/trips/assistant/notes/{id}", trips.HandleDeleteNote(db))
				r.Get("/trips/{id}/prices", trips.HandlePrices(db))
				r.Post("/trips/{id}/prices/search", trips.HandleSearchPrices(db))
			})

			// Family roster (trips' travellers, the hall of fame's runners):
			// readable by every signed-in user, edited by admins.
			r.Get("/family", trips.HandleListPeople(db))
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireAdmin())
				r.Post("/family", trips.HandleAddPerson(db))
				r.Put("/family/{id}", trips.HandleUpdatePerson(db))
				r.Delete("/family/{id}", trips.HandleDeletePerson(db))
			})

			// Race catalog — gated by "races" feature. The catalog is shared,
			// so editing it is admin-only; watches are per user.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "races"))
				r.Get("/races", races.HandleList(db))
				r.Get("/races/{id}", races.HandleGet(db))
				r.Put("/races/{id}/watch", races.HandleSetWatch(db))
				r.Post("/races/{id}/research", races.HandleStartResearch(db))
				r.Post("/races/{id}/stride", races.HandleLinkStride(db))
				r.Delete("/races/{id}/stride", races.HandleUnlinkStride(db))
				r.Post("/races/calendar/sync", races.HandleCalendarSync(db))
				r.Get("/races/ledger", races.HandleLedger(db))
				r.Get("/races/series", races.HandleSeries(db))
				r.Post("/races/series/finishes", races.HandleSaveFinish(db))
				r.Delete("/races/series/finishes", races.HandleDeleteFinish(db))
				r.Get("/races/results", races.HandleListResults(db))
				r.Post("/races/results", races.HandleCreateResult(db))
				r.Post("/races/results/confirm", races.HandleConfirmResults(db))
				r.Post("/races/results/lookup-missing", races.HandleLookupMissingTimes(db))
				r.Put("/races/results/{id}", races.HandleUpdateResult(db))
				r.Delete("/races/results/{id}", races.HandleDeleteResult(db))
				r.Post("/races/results/{id}/lookup", races.HandleLookupTime(db))
				r.Delete("/races/{id}/watch", races.HandleDeleteWatch(db))
				r.Group(func(r chi.Router) {
					r.Use(auth.RequireAdmin())
					r.Post("/races", races.HandleCreate(db))
					r.Put("/races/{id}", races.HandleUpdate(db))
					r.Delete("/races/{id}", races.HandleDelete(db))
					r.Post("/races/{id}/deadlines", races.HandleCreateDeadline(db))
					r.Put("/races/deadlines/{id}", races.HandleUpdateDeadline(db))
					r.Delete("/races/deadlines/{id}", races.HandleDeleteDeadline(db))
					r.Get("/races/research/runs", races.HandleResearchLog(db))
					r.Post("/races/research/discover", races.HandleStartDiscovery(db))
					r.Put("/races/research/settings", races.HandleSaveResearchSettings(db))
					r.Post("/races/local/sync", races.HandleLocalSync(db))
				})
			})

			// Recipes — gated by "recipes" feature (routes in recipes.RegisterRoutes).
			recipes.RegisterRoutes(r, db)

			// Livestream (Hytte-krwxy) — gated by "livestream" feature. Proxies
			// WHIP/WHEP/HLS to the localhost MediaMTX server (docs/livestream.md).
			livestream.RegisterRoutes(r, db)

			// Infrastructure monitoring — gated by "infra" feature.
			r.Group(func(r chi.Router) {
				r.Use(auth.RequireFeature(db, "infra"))
				r.Get("/infra/status", infra.StatusHandler(db, infraRegistry))
				r.Get("/infra/modules", infra.ModulesListHandler(db, infraRegistry))
				r.Put("/infra/modules/{name}", infra.ModuleToggleHandler(db, infraRegistry))
				r.Get("/infra/modules/{name}/detail", infra.ModuleDetailHandler(db, infraRegistry))

				// Infra: health check service management.
				r.Get("/infra/health-checks", infra.ListHealthServicesHandler(db))
				r.Post("/infra/health-checks", infra.AddHealthServiceHandler(db))
				r.Delete("/infra/health-checks/{id}", infra.DeleteHealthServiceHandler(db))

				// Infra: SSL certificate host management.
				r.Get("/infra/ssl-certs", infra.ListSSLHostsHandler(db))
				r.Post("/infra/ssl-certs", infra.AddSSLHostHandler(db))
				r.Delete("/infra/ssl-certs/{id}", infra.DeleteSSLHostHandler(db))

				// Infra: uptime history.
				r.Get("/infra/uptime", infra.UptimeHistoryHandler(db))
				r.Delete("/infra/uptime", infra.ClearUptimeHistoryHandler(db))

				// Infra: Hetzner API token management (shared by VPS stats and bandwidth modules).
				r.Get("/infra/hetzner/token", infra.HetznerTokenGetHandler(db))
				r.Put("/infra/hetzner/token", infra.HetznerTokenSetHandler(db))
				r.Delete("/infra/hetzner/token", infra.HetznerTokenDeleteHandler(db))

				// Infra: Docker host management.
				r.Get("/infra/docker-hosts", infra.ListDockerHostsHandler(db))
				r.Post("/infra/docker-hosts", infra.AddDockerHostHandler(db))
				r.Delete("/infra/docker-hosts/{id}", infra.DeleteDockerHostHandler(db))

				// Infra: GitHub Actions token and repository management.
				r.Get("/infra/github/token", infra.GitHubTokenGetHandler(db))
				r.Put("/infra/github/token", infra.GitHubTokenSetHandler(db))
				r.Delete("/infra/github/token", infra.GitHubTokenDeleteHandler(db))
				r.Get("/infra/github/repos", infra.ListGitHubReposHandler(db))
				r.Post("/infra/github/repos", infra.AddGitHubRepoHandler(db))
				r.Delete("/infra/github/repos/{id}", infra.DeleteGitHubRepoHandler(db))

				// Infra: DNS monitoring.
				r.Get("/infra/dns-monitors", infra.ListDNSMonitorsHandler(db))
				r.Post("/infra/dns-monitors", infra.AddDNSMonitorHandler(db))
				r.Delete("/infra/dns-monitors/{id}", infra.DeleteDNSMonitorHandler(db))

				// Infra: systemd service monitoring.
				r.Get("/infra/systemd-services", infra.ListSystemdServicesHandler(db))
				r.Post("/infra/systemd-services", infra.AddSystemdServiceHandler(db))
				r.Delete("/infra/systemd-services/{id}", infra.DeleteSystemdServiceHandler(db))

				// Infra: tool version info (admin-only to avoid fingerprinting).
				r.With(auth.RequireAdmin()).Get("/infra/versions", infra.VersionsHandler())
				r.With(auth.RequireAdmin()).Get("/infra/latest-versions", infra.LatestVersionsHandler())

				// Infra: tool update actions (admin-only).
				r.With(auth.RequireAdmin()).Post("/infra/update/{tool}", infra.UpdateToolHandler())

				// Infra: Node.js major version upgrade (admin-only).
				r.With(auth.RequireAdmin()).Get("/infra/node-lts-versions", infra.NodeLTSVersionsHandler())
				r.With(auth.RequireAdmin()).Post("/infra/node-major-upgrade", infra.NodeMajorUpgradeHandler())

				// Infra: per-module preferences.
				r.Get("/infra/modules/preferences", infra.AllModulePreferencesHandler(db))
				r.Get("/infra/modules/{name}/preferences", infra.ModulePreferencesGetHandler(db, infraRegistry))
				r.Put("/infra/modules/{name}/preferences", infra.ModulePreferencesPutHandler(db, infraRegistry))
				r.Delete("/infra/modules/{name}/preferences", infra.ModulePreferencesDeleteHandler(db, infraRegistry))
			})
		})
	})

	// Short link redirect (outside /api, public).
	r.Get("/go/{code}", links.RedirectHandler(db))

	// Serve static files from ./web/dist with SPA fallback.
	spaHandler := spaFileServer("web/dist")
	r.Handle("/*", spaHandler)

	return r
}

// spaFileServer serves static files and falls back to index.html for SPA
// client-side routing.
func spaFileServer(dir string) http.HandlerFunc {
	absDir, _ := filepath.Abs(dir)

	return func(w http.ResponseWriter, r *http.Request) {
		// Strip leading slash and clean the path.
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}

		fullPath := filepath.Join(absDir, filepath.FromSlash(path))

		// Check if the file exists.
		info, err := os.Stat(fullPath)
		if err != nil || info.IsDir() {
			// SPA fallback: serve index.html for any route that doesn't match
			// a static file.
			http.ServeFile(w, r, filepath.Join(absDir, "index.html"))
			return
		}

		// Prevent directory listing.
		if info.Mode().Type() == fs.ModeDir {
			http.ServeFile(w, r, filepath.Join(absDir, "index.html"))
			return
		}

		http.ServeFile(w, r, fullPath)
	}
}
