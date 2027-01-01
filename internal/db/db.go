package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Robin831/Hytte/internal/encryption"
	_ "modernc.org/sqlite"
)

// hashSessionToken returns the SHA-256 hex digest of a session token.
// Duplicated from auth package to avoid circular imports.
func hashSessionToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// Init opens a SQLite database at the given path with WAL mode enabled and
// creates the schema if it does not already exist.
func Init(path string) (*sql.DB, error) {
	// Embed PRAGMAs in the DSN so they are applied to every new connection
	// opened by database/sql's pool. This lets the pool hold more than one
	// connection (benefiting WAL concurrent reads) while still guaranteeing
	// foreign_keys=ON on each one. busy_timeout makes a writer wait (up to
	// 5 s) for another connection's write transaction instead of failing
	// immediately with SQLITE_BUSY — WAL still allows only one writer.
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if err := createSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}

	return db, nil
}

// preCreateMigrations runs ALTER TABLE renames that the main schema block in
// createSchema assumes are already in place. The schema block is idempotent
// for tables (CREATE TABLE IF NOT EXISTS) but the CREATE INDEX statements
// reference column names directly — if a legacy install still has the old
// column name, the schema block fails. Anything that renames a column the
// schema block then references must live here, not in the post-schema
// migration pass at the bottom of createSchema.
func preCreateMigrations(db *sql.DB) error {
	// family_chat_* (Hytte-56j7): the initial schema bead used *_enc column
	// names for fields stored encrypted at rest, plus owner_id / sender_id.
	// The REST handlers bead switched to plain column names (the encryption
	// happens in application code, the column type doesn't change) and to
	// *_user_id for the FKs to users(id). Each rename is idempotent via a
	// pragma_table_info check.
	renames := []struct {
		table   string
		oldName string
		newName string
	}{
		{"family_chat_conversations", "name_enc", "name"},
		{"family_chat_conversations", "owner_id", "owner_user_id"},
		{"family_chat_messages", "body_enc", "body"},
		{"family_chat_messages", "attachment_path_enc", "attachment_path"},
		{"family_chat_messages", "sender_id", "sender_user_id"},
	}
	for _, r := range renames {
		if err := renameColumnIfExists(db, r.table, r.oldName, r.newName); err != nil {
			return err
		}
	}
	return nil
}

// renameColumnIfExists renames a column if (and only if) the table exists and
// still has the old column name. It is a no-op on fresh installs (where the
// table was just created with the new column name) and on already-migrated
// installs.
func renameColumnIfExists(db *sql.DB, table, oldName, newName string) error {
	var hasOld int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`,
		table, oldName,
	).Scan(&hasOld); err != nil {
		return fmt.Errorf("check %s.%s: %w", table, oldName, err)
	}
	if hasOld == 0 {
		return nil
	}
	stmt := fmt.Sprintf(`ALTER TABLE %s RENAME COLUMN %s TO %s`, table, oldName, newName)
	if _, err := db.Exec(stmt); err != nil {
		return fmt.Errorf("rename %s.%s -> %s: %w", table, oldName, newName, err)
	}
	return nil
}

func createSchema(db *sql.DB) error {
	if err := preCreateMigrations(db); err != nil {
		return err
	}

	schema := `
	-- schema_migrations stores global one-time migration sentinels (e.g. data
	-- encryption). It is separate from user_preferences (which is per-user)
	-- so that database-wide migrations can be tracked independently.
	CREATE TABLE IF NOT EXISTS schema_migrations (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS users (
		id         INTEGER PRIMARY KEY,
		email      TEXT UNIQUE NOT NULL,
		name       TEXT NOT NULL,
		picture    TEXT NOT NULL DEFAULT '',
		google_id  TEXT UNIQUE NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS sessions (
		token      TEXT PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		expires_at DATETIME NOT NULL,
		user_agent TEXT NOT NULL DEFAULT '',
		ip_address TEXT NOT NULL DEFAULT '',
		last_seen_at DATETIME
	);

	CREATE TABLE IF NOT EXISTS user_preferences (
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		key     TEXT NOT NULL,
		value   TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, key)
	);

	CREATE TABLE IF NOT EXISTS short_links (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		code       TEXT UNIQUE NOT NULL,
		target_url TEXT NOT NULL,
		title      TEXT NOT NULL DEFAULT '',
		clicks     INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS webhook_endpoints (
		id         TEXT PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS webhook_requests (
		id          INTEGER PRIMARY KEY,
		endpoint_id TEXT NOT NULL REFERENCES webhook_endpoints(id) ON DELETE CASCADE,
		method      TEXT NOT NULL,
		headers     TEXT NOT NULL DEFAULT '{}',
		body        TEXT NOT NULL DEFAULT '',
		query       TEXT NOT NULL DEFAULT '',
		remote_addr TEXT NOT NULL DEFAULT '',
		received_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE INDEX IF NOT EXISTS idx_webhook_requests_endpoint_received
		ON webhook_requests(endpoint_id, received_at);

	CREATE TABLE IF NOT EXISTS notes (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		title      TEXT NOT NULL DEFAULT '',
		content    TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS note_tags (
		note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
		tag     TEXT NOT NULL,
		PRIMARY KEY (note_id, tag)
	);

	CREATE INDEX IF NOT EXISTS idx_notes_user_id ON notes(user_id);
	CREATE INDEX IF NOT EXISTS idx_note_tags_tag ON note_tags(tag);

	CREATE TABLE IF NOT EXISTS vapid_keys (
		id          INTEGER PRIMARY KEY,
		public_key  TEXT NOT NULL,
		private_key TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS push_subscriptions (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		endpoint   TEXT NOT NULL,
		p256dh     TEXT NOT NULL,
		auth       TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, endpoint)
	);

	CREATE TABLE IF NOT EXISTS workouts (
		id                  INTEGER PRIMARY KEY,
		user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		sport               TEXT NOT NULL DEFAULT 'other',
		sub_sport           TEXT NOT NULL DEFAULT '',
		is_indoor           INTEGER NOT NULL DEFAULT 0,
		title               TEXT NOT NULL DEFAULT '',
		title_source        TEXT NOT NULL DEFAULT '',
		started_at          TEXT NOT NULL DEFAULT '',
		duration_seconds    INTEGER NOT NULL DEFAULT 0,
		distance_meters     REAL NOT NULL DEFAULT 0,
		avg_heart_rate      INTEGER NOT NULL DEFAULT 0,
		max_heart_rate      INTEGER NOT NULL DEFAULT 0,
		avg_pace_sec_per_km REAL NOT NULL DEFAULT 0,
		avg_cadence         INTEGER NOT NULL DEFAULT 0,
		calories            INTEGER NOT NULL DEFAULT 0,
		ascent_meters       REAL NOT NULL DEFAULT 0,
		descent_meters      REAL NOT NULL DEFAULT 0,
		analysis_status     TEXT NOT NULL DEFAULT '',
		fit_file_hash       TEXT NOT NULL DEFAULT '',
		created_at          TEXT NOT NULL DEFAULT '',
		training_load       REAL,
		hr_drift_pct        REAL,
		pace_cv_pct         REAL,
		race_id             INTEGER REFERENCES stride_races(id) ON DELETE SET NULL,
		UNIQUE(user_id, fit_file_hash)
	);

	CREATE INDEX IF NOT EXISTS idx_workouts_user_id ON workouts(user_id);

	CREATE TABLE IF NOT EXISTS lactate_tests (
		id                  INTEGER PRIMARY KEY,
		user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		workout_id          INTEGER REFERENCES workouts(id) ON DELETE SET NULL,
		date                TEXT NOT NULL DEFAULT '',
		comment             TEXT NOT NULL DEFAULT '',
		protocol_type       TEXT NOT NULL DEFAULT 'standard',
		warmup_duration_min INTEGER NOT NULL DEFAULT 10,
		stage_duration_min  INTEGER NOT NULL DEFAULT 5,
		start_speed_kmh     REAL NOT NULL DEFAULT 11.5,
		speed_increment_kmh REAL NOT NULL DEFAULT 0.5,
		created_at          TEXT NOT NULL DEFAULT '',
		updated_at          TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_lactate_tests_user_id ON lactate_tests(user_id);

	CREATE TABLE IF NOT EXISTS lactate_test_stages (
		id             INTEGER PRIMARY KEY,
		test_id        INTEGER NOT NULL REFERENCES lactate_tests(id) ON DELETE CASCADE,
		stage_number   INTEGER NOT NULL,
		speed_kmh      REAL NOT NULL,
		lactate_mmol   REAL NOT NULL,
		heart_rate_bpm INTEGER NOT NULL DEFAULT 0,
		rpe            INTEGER,
		notes          TEXT NOT NULL DEFAULT '',
		UNIQUE(test_id, stage_number)
	);

	CREATE INDEX IF NOT EXISTS idx_lactate_test_stages_test_id ON lactate_test_stages(test_id);
	CREATE INDEX IF NOT EXISTS idx_workouts_started_at ON workouts(user_id, started_at);

	CREATE TABLE IF NOT EXISTS workout_laps (
		id                  INTEGER PRIMARY KEY,
		workout_id          INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		lap_number          INTEGER NOT NULL,
		start_offset_ms     INTEGER NOT NULL DEFAULT 0,
		duration_seconds    REAL NOT NULL DEFAULT 0,
		distance_meters     REAL NOT NULL DEFAULT 0,
		avg_heart_rate      INTEGER NOT NULL DEFAULT 0,
		max_heart_rate      INTEGER NOT NULL DEFAULT 0,
		avg_pace_sec_per_km REAL NOT NULL DEFAULT 0,
		avg_cadence         INTEGER NOT NULL DEFAULT 0,
		UNIQUE(workout_id, lap_number)
	);

	CREATE INDEX IF NOT EXISTS idx_workout_laps_workout_id ON workout_laps(workout_id);

	CREATE TABLE IF NOT EXISTS workout_samples (
		workout_id INTEGER PRIMARY KEY REFERENCES workouts(id) ON DELETE CASCADE,
		data       TEXT NOT NULL DEFAULT '[]'
	);

	CREATE TABLE IF NOT EXISTS workout_tags (
		workout_id INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		tag        TEXT NOT NULL,
		PRIMARY KEY (workout_id, tag)
	);

	CREATE INDEX IF NOT EXISTS idx_workout_tags_tag ON workout_tags(tag);

	CREATE TABLE IF NOT EXISTS workout_analyses (
		id               INTEGER PRIMARY KEY,
		user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		workout_id       INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		analysis_type    TEXT NOT NULL DEFAULT 'tag',
		model            TEXT NOT NULL,
		prompt           TEXT NOT NULL,
		response_json    TEXT NOT NULL,
		tags             TEXT NOT NULL DEFAULT '',
		summary          TEXT NOT NULL DEFAULT '',
		title            TEXT NOT NULL DEFAULT '',
		confidence_score REAL NOT NULL DEFAULT 0,
		confidence_note  TEXT NOT NULL DEFAULT '',
		created_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		UNIQUE(user_id, workout_id, analysis_type)
	);

	CREATE TABLE IF NOT EXISTS infra_module_config (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		module     TEXT NOT NULL,
		enabled    BOOLEAN NOT NULL DEFAULT 1,
		updated_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, module)
	);

	CREATE INDEX IF NOT EXISTS idx_infra_module_config_user_id ON infra_module_config(user_id);

	CREATE TABLE IF NOT EXISTS infra_health_services (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		url        TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_health_services_user_id ON infra_health_services(user_id);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_infra_health_services_user_name ON infra_health_services(user_id, name);

	CREATE TABLE IF NOT EXISTS infra_ssl_hosts (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		hostname   TEXT NOT NULL,
		port       INTEGER NOT NULL DEFAULT 443,
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_ssl_hosts_user_id ON infra_ssl_hosts(user_id);

	CREATE TABLE IF NOT EXISTS infra_uptime_history (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		module     TEXT NOT NULL,
		target     TEXT NOT NULL,
		status     TEXT NOT NULL,
		message    TEXT NOT NULL DEFAULT '',
		checked_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_uptime_user_checked
		ON infra_uptime_history(user_id, checked_at DESC);

	CREATE TABLE IF NOT EXISTS infra_hetzner_config (
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		api_token  TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS infra_docker_hosts (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		url        TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_docker_hosts_user_id ON infra_docker_hosts(user_id);

	CREATE TABLE IF NOT EXISTS infra_github_config (
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		api_token  TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS infra_github_repos (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		owner      TEXT NOT NULL,
		repo       TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_github_repos_user_id ON infra_github_repos(user_id);

	CREATE TABLE IF NOT EXISTS infra_dns_monitors (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name        TEXT NOT NULL,
		hostname    TEXT NOT NULL,
		record_type TEXT NOT NULL DEFAULT 'A',
		created_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_dns_monitors_user_id ON infra_dns_monitors(user_id);

	CREATE TABLE IF NOT EXISTS infra_systemd_services (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		unit       TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_infra_systemd_services_user_id ON infra_systemd_services(user_id);

	CREATE TABLE IF NOT EXISTS infra_module_preferences (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		module     TEXT NOT NULL,
		key        TEXT NOT NULL,
		value      TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, module, key)
	);

	CREATE INDEX IF NOT EXISTS idx_infra_module_preferences_user_module ON infra_module_preferences(user_id, module);

	CREATE TABLE IF NOT EXISTS training_insights (
		workout_id INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		response   TEXT NOT NULL DEFAULT '{}',
		model      TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (workout_id, user_id)
	);

	CREATE INDEX IF NOT EXISTS idx_training_insights_user_id ON training_insights(user_id);

	CREATE TABLE IF NOT EXISTS comparison_analyses (
		id            INTEGER PRIMARY KEY,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		workout_id_a  INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		workout_id_b  INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		model         TEXT NOT NULL DEFAULT '',
		prompt        TEXT NOT NULL DEFAULT '',
		response_json TEXT NOT NULL DEFAULT '{}',
		created_at    TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, workout_id_a, workout_id_b)
	);

	CREATE INDEX IF NOT EXISTS idx_comparison_analyses_user_workout_b ON comparison_analyses(user_id, workout_id_b);

	-- Invite list: emails an admin has invited that have not signed in yet.
	-- Sign-in is refused for Google accounts that are neither an existing
	-- user nor on this list (auth.SignInAllowed).
	CREATE TABLE IF NOT EXISTS invited_emails (
		email      TEXT PRIMARY KEY,
		invited_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS user_features (
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		feature_key TEXT NOT NULL,
		enabled     INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (user_id, feature_key)
	);

	CREATE TABLE IF NOT EXISTS chat_conversations (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		title      TEXT NOT NULL DEFAULT '',
		model      TEXT NOT NULL,
		session_id TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
	);

	CREATE INDEX IF NOT EXISTS idx_chat_conversations_user_id ON chat_conversations(user_id);

	CREATE TABLE IF NOT EXISTS chat_messages (
		id              INTEGER PRIMARY KEY,
		conversation_id INTEGER NOT NULL REFERENCES chat_conversations(id) ON DELETE CASCADE,
		role            TEXT NOT NULL,
		content         TEXT NOT NULL,
		created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
	);

	CREATE INDEX IF NOT EXISTS idx_chat_messages_conversation_id ON chat_messages(conversation_id);

	CREATE TABLE IF NOT EXISTS weekly_load (
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_start    TEXT NOT NULL,
		easy_load     REAL NOT NULL DEFAULT 0,
		hard_load     REAL NOT NULL DEFAULT 0,
		total_load    REAL NOT NULL DEFAULT 0,
		workout_count INTEGER NOT NULL DEFAULT 0,
		updated_at    TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, week_start)
	);

	CREATE TABLE IF NOT EXISTS training_summaries (
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		period        TEXT NOT NULL DEFAULT 'week',
		week_start    TEXT NOT NULL,
		status        TEXT NOT NULL DEFAULT '',
		acr           REAL,
		acute_load    REAL NOT NULL DEFAULT 0,
		chronic_load  REAL NOT NULL DEFAULT 0,
		prompt        TEXT NOT NULL DEFAULT '',
		response_json TEXT NOT NULL DEFAULT '',
		model         TEXT NOT NULL DEFAULT '',
		updated_at    TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, period, week_start)
	);

	CREATE TABLE IF NOT EXISTS vo2max_estimates (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		workout_id   INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
		vo2max       REAL NOT NULL,
		method       TEXT NOT NULL DEFAULT '',
		estimated_at TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, workout_id)
	);

	CREATE INDEX IF NOT EXISTS idx_vo2max_estimates_user_estimated ON vo2max_estimates(user_id, estimated_at);

	-- Kids Stars: parent-child account linking (Hytte-29xk)
	CREATE TABLE IF NOT EXISTS family_links (
		id           INTEGER PRIMARY KEY,
		parent_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		nickname     TEXT NOT NULL DEFAULT '',
		avatar_emoji TEXT NOT NULL DEFAULT '⭐',
		created_at   TEXT NOT NULL DEFAULT '',
		UNIQUE(parent_id, child_id),
		UNIQUE(child_id)
	);

	CREATE INDEX IF NOT EXISTS idx_family_links_parent ON family_links(parent_id);
	CREATE INDEX IF NOT EXISTS idx_family_links_child ON family_links(child_id);

	-- Kids Stars: invite codes for linking child accounts (single-use, 24h TTL)
	CREATE TABLE IF NOT EXISTS invite_codes (
		id         INTEGER PRIMARY KEY,
		code       TEXT NOT NULL UNIQUE,
		parent_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		used       INTEGER NOT NULL DEFAULT 0,
		expires_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_invite_codes_parent ON invite_codes(parent_id);

	-- Kids Stars: immutable ledger of stars earned/spent (Hytte-29xk)
	CREATE TABLE IF NOT EXISTS star_transactions (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		amount       INTEGER NOT NULL,
		reason       TEXT NOT NULL,
		description  TEXT NOT NULL DEFAULT '',
		reference_id INTEGER,
		created_at   TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_star_transactions_user ON star_transactions(user_id, created_at);

	-- Kids Stars: denormalized balance cache (Hytte-29xk)
	CREATE TABLE IF NOT EXISTS star_balances (
		user_id         INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		total_earned    INTEGER NOT NULL DEFAULT 0,
		total_spent     INTEGER NOT NULL DEFAULT 0,
		current_balance INTEGER GENERATED ALWAYS AS (total_earned - total_spent) STORED
	);

	-- Kids Stars: XP/level tracking (Hytte-29xk)
	CREATE TABLE IF NOT EXISTS user_levels (
		user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		xp      INTEGER NOT NULL DEFAULT 0,
		level   INTEGER NOT NULL DEFAULT 1,
		title   TEXT NOT NULL DEFAULT 'Rookie Runner'
	);

	-- Kids Stars: workout streak tracking (Hytte-pddz)
	CREATE TABLE IF NOT EXISTS streaks (
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		streak_type   TEXT NOT NULL,
		current_count INTEGER NOT NULL DEFAULT 0,
		longest_count INTEGER NOT NULL DEFAULT 0,
		last_activity TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, streak_type)
	);

	-- Badge definitions: all available badges seeded at startup (Hytte-w1k4)
	CREATE TABLE IF NOT EXISTS badge_definitions (
		id          INTEGER PRIMARY KEY,
		key         TEXT UNIQUE NOT NULL,
		name        TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		category    TEXT NOT NULL DEFAULT '',
		icon        TEXT NOT NULL DEFAULT '🏅',
		xp_reward   INTEGER NOT NULL DEFAULT 0
	);

	-- User badges: records of badges earned by users (Hytte-w1k4)
	CREATE TABLE IF NOT EXISTS user_badges (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		badge_key  TEXT NOT NULL,
		earned_at  TEXT NOT NULL DEFAULT '',
		workout_id INTEGER REFERENCES workouts(id) ON DELETE SET NULL,
		UNIQUE(user_id, badge_key)
	);

	CREATE INDEX IF NOT EXISTS idx_user_badges_user_id ON user_badges(user_id);

	-- Family rewards: parent-defined reward catalog (Hytte-jdzp)
	CREATE TABLE IF NOT EXISTS family_rewards (
		id           INTEGER PRIMARY KEY,
		parent_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		title        TEXT NOT NULL DEFAULT '',
		description  TEXT NOT NULL DEFAULT '',
		star_cost    INTEGER NOT NULL DEFAULT 0,
		icon_emoji   TEXT NOT NULL DEFAULT '🎁',
		is_active    INTEGER NOT NULL DEFAULT 1,
		max_claims   INTEGER,
		parent_note  TEXT NOT NULL DEFAULT '',
		created_at   TEXT NOT NULL DEFAULT '',
		updated_at   TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_family_rewards_parent ON family_rewards(parent_id);

	-- Reward claims: child requests to redeem a reward (Hytte-jdzp)
	CREATE TABLE IF NOT EXISTS reward_claims (
		id          INTEGER PRIMARY KEY,
		reward_id   INTEGER NOT NULL REFERENCES family_rewards(id) ON DELETE CASCADE,
		child_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		status      TEXT NOT NULL DEFAULT 'pending',
		stars_spent INTEGER NOT NULL DEFAULT 0,
		note        TEXT NOT NULL DEFAULT '',
		resolved_at TEXT,
		created_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_reward_claims_reward ON reward_claims(reward_id);
	CREATE INDEX IF NOT EXISTS idx_reward_claims_child ON reward_claims(child_id);
	CREATE INDEX IF NOT EXISTS idx_reward_claims_status ON reward_claims(status);

	-- Streak shields: parent-granted streak protections (Hytte-otrj)
	CREATE TABLE IF NOT EXISTS streak_shields (
		id          INTEGER PRIMARY KEY,
		parent_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		used_at     TEXT NOT NULL DEFAULT '',
		shield_date TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_streak_shields_lookup ON streak_shields(parent_id, child_id, used_at);
	CREATE INDEX IF NOT EXISTS idx_streak_shields_child_date ON streak_shields(child_id, shield_date);

	-- Weekly bonus evaluation idempotency guard (Hytte-z8uu)
	CREATE TABLE IF NOT EXISTS weekly_bonus_evaluations (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_key     TEXT NOT NULL,
		evaluated_at TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, week_key)
	);

	-- Push notification dedup log (Hytte-17ay): persists sent keys across restarts.
	CREATE TABLE IF NOT EXISTS daemon_notification_sent (
		user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		key      TEXT NOT NULL,
		sent_at  TEXT NOT NULL,
		PRIMARY KEY (user_id, key)
	);

	-- Family challenges: parent-created challenges for children (Hytte-o9tm)
	CREATE TABLE IF NOT EXISTS family_challenges (
		id             INTEGER PRIMARY KEY,
		creator_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		title          TEXT NOT NULL DEFAULT '',
		description    TEXT NOT NULL DEFAULT '',
		challenge_type TEXT NOT NULL DEFAULT 'custom',
		target_value   REAL NOT NULL DEFAULT 0,
		star_reward    INTEGER NOT NULL DEFAULT 0,
		start_date     TEXT NOT NULL DEFAULT '',
		end_date       TEXT NOT NULL DEFAULT '',
		is_active      INTEGER NOT NULL DEFAULT 1,
		is_system      INTEGER NOT NULL DEFAULT 0,
		created_at     TEXT NOT NULL DEFAULT '',
		updated_at     TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_family_challenges_creator ON family_challenges(creator_id);

	-- Challenge participants: children enrolled in a challenge (Hytte-o9tm)
	CREATE TABLE IF NOT EXISTS challenge_participants (
		id           INTEGER PRIMARY KEY,
		challenge_id INTEGER NOT NULL REFERENCES family_challenges(id) ON DELETE CASCADE,
		child_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		added_at     TEXT NOT NULL DEFAULT '',
		completed_at TEXT NOT NULL DEFAULT '',
		UNIQUE(challenge_id, child_id)
	);

	CREATE INDEX IF NOT EXISTS idx_challenge_participants_challenge ON challenge_participants(challenge_id);
	CREATE INDEX IF NOT EXISTS idx_challenge_participants_child ON challenge_participants(child_id);

	-- Story journey: per-user progress through a themed map (Hytte-olyq)
	CREATE TABLE IF NOT EXISTS story_journeys (
		id               INTEGER PRIMARY KEY,
		user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		theme            TEXT NOT NULL DEFAULT 'middle_earth',
		total_distance_m REAL NOT NULL DEFAULT 0,
		created_at       TEXT NOT NULL DEFAULT '',
		updated_at       TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id)
	);

	-- Star savings account: child piggy bank with 24h withdrawal delay (Hytte-0fda)
	CREATE TABLE IF NOT EXISTS star_savings (
		user_id                 INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		balance                 INTEGER NOT NULL DEFAULT 0,
		pending_withdrawal      INTEGER NOT NULL DEFAULT 0,
		withdrawal_available_at TEXT NOT NULL DEFAULT '',
		updated_at              TEXT NOT NULL DEFAULT ''
	);

	-- Savings interest payment dedup guard (Hytte-0fda): one row per ISO week prevents double-pay
	CREATE TABLE IF NOT EXISTS savings_interest_payments (
		week_key TEXT NOT NULL PRIMARY KEY,
		paid_at  TEXT NOT NULL DEFAULT ''
	);

	-- Notification deduplication log (Hytte-9kw6): tracks recently sent notifications
	-- to prevent duplicate alerts for the same event within a cooldown window.
	CREATE TABLE IF NOT EXISTS notification_log (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		notif_type TEXT NOT NULL,
		reference  TEXT NOT NULL DEFAULT '',
		sent_at    TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_notification_log_lookup
		ON notification_log(user_id, notif_type, reference, sent_at);

	-- Ensure notification_log does not grow without bound by keeping only the most recent
	-- row per (user_id, notif_type, reference). Older rows for the same logical event
	-- are pruned automatically on insert.
	CREATE TRIGGER IF NOT EXISTS notification_log_prune_duplicates
	AFTER INSERT ON notification_log
	BEGIN
		DELETE FROM notification_log
		WHERE user_id = NEW.user_id
			AND notif_type = NEW.notif_type
			AND reference = NEW.reference
			AND id < NEW.id;
	END;

	-- Workout Bingo: per-user weekly 3x3 bingo cards (Hytte-gt09)
	CREATE TABLE IF NOT EXISTS bingo_cards (
		id              INTEGER PRIMARY KEY,
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_key        TEXT NOT NULL,
		cells           TEXT NOT NULL DEFAULT '[]',
		completed_lines TEXT NOT NULL DEFAULT '[]',
		jackpot_awarded INTEGER NOT NULL DEFAULT 0,
		created_at      TEXT NOT NULL DEFAULT '',
		updated_at      TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, week_key)
	);

	-- Allowance: chore definitions created by parents (Hytte-z0v7)
	CREATE TABLE IF NOT EXISTS allowance_chores (
		id                INTEGER PRIMARY KEY,
		parent_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id          INTEGER REFERENCES users(id) ON DELETE CASCADE,
		name              TEXT NOT NULL DEFAULT '',
		description       TEXT NOT NULL DEFAULT '',
		amount            REAL NOT NULL DEFAULT 0,
		currency          TEXT NOT NULL DEFAULT 'NOK',
		frequency         TEXT NOT NULL DEFAULT 'daily',
		icon              TEXT NOT NULL DEFAULT '🧹',
		requires_approval INTEGER NOT NULL DEFAULT 1,
		active            INTEGER NOT NULL DEFAULT 1,
		created_at        TEXT NOT NULL DEFAULT '',
		completion_mode   TEXT NOT NULL DEFAULT 'solo',
		min_team_size     INTEGER NOT NULL DEFAULT 2,
		team_bonus_pct    REAL NOT NULL DEFAULT 10.0
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_chores_parent ON allowance_chores(parent_id);
	CREATE INDEX IF NOT EXISTS idx_allowance_chores_child ON allowance_chores(child_id);

	-- Allowance: chore completions claimed by kids and approved by parents (Hytte-z0v7)
	CREATE TABLE IF NOT EXISTS allowance_completions (
		id            INTEGER PRIMARY KEY,
		chore_id      INTEGER NOT NULL REFERENCES allowance_chores(id) ON DELETE CASCADE,
		child_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		date          TEXT NOT NULL,
		status        TEXT NOT NULL DEFAULT 'pending',
		approved_by   INTEGER REFERENCES users(id),
		approved_at   TEXT,
		notes         TEXT NOT NULL DEFAULT '',
		quality_bonus REAL NOT NULL DEFAULT 0,
		created_at    TEXT NOT NULL DEFAULT '',
		UNIQUE(chore_id, child_id, date)
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_completions_chore ON allowance_completions(chore_id);
	CREATE INDEX IF NOT EXISTS idx_allowance_completions_child ON allowance_completions(child_id, date);

	-- Allowance: one-off extra tasks posted by parents (Hytte-z0v7)
	CREATE TABLE IF NOT EXISTS allowance_extras (
		id           INTEGER PRIMARY KEY,
		parent_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id     INTEGER REFERENCES users(id) ON DELETE CASCADE,
		name         TEXT NOT NULL DEFAULT '',
		amount       REAL NOT NULL DEFAULT 0,
		currency     TEXT NOT NULL DEFAULT 'NOK',
		status       TEXT NOT NULL DEFAULT 'open',
		claimed_by   INTEGER REFERENCES users(id),
		completed_at TEXT,
		approved_at  TEXT,
		expires_at   TEXT,
		created_at   TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_extras_parent ON allowance_extras(parent_id);
	CREATE INDEX IF NOT EXISTS idx_allowance_extras_status ON allowance_extras(status);

	-- Allowance: configurable bonus rules per parent (Hytte-z0v7)
	CREATE TABLE IF NOT EXISTS allowance_bonus_rules (
		id          INTEGER PRIMARY KEY,
		parent_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		type        TEXT NOT NULL,
		multiplier  REAL NOT NULL DEFAULT 1.0,
		flat_amount REAL NOT NULL DEFAULT 0,
		active      INTEGER NOT NULL DEFAULT 1,
		UNIQUE(parent_id, type)
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_bonus_rules_parent ON allowance_bonus_rules(parent_id);

	-- Allowance: weekly payout summaries per child (Hytte-z0v7)
	CREATE TABLE IF NOT EXISTS allowance_payouts (
		id           INTEGER PRIMARY KEY,
		parent_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_start   TEXT NOT NULL,
		base_amount  REAL NOT NULL DEFAULT 0,
		bonus_amount REAL NOT NULL DEFAULT 0,
		total_amount REAL NOT NULL DEFAULT 0,
		currency     TEXT NOT NULL DEFAULT 'NOK',
		paid_out     INTEGER NOT NULL DEFAULT 0,
		paid_at      TEXT,
		created_at   TEXT NOT NULL DEFAULT '',
		UNIQUE(parent_id, child_id, week_start)
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_payouts_parent ON allowance_payouts(parent_id, week_start);
	CREATE INDEX IF NOT EXISTS idx_allowance_payouts_child ON allowance_payouts(child_id, week_start);

	-- Allowance: per-child configuration (base weekly amount, auto-approve hours) (Hytte-z0v7)
	CREATE TABLE IF NOT EXISTS allowance_settings (
		id                 INTEGER PRIMARY KEY,
		parent_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		base_weekly_amount REAL NOT NULL DEFAULT 0,
		currency           TEXT NOT NULL DEFAULT 'NOK',
		auto_approve_hours INTEGER NOT NULL DEFAULT 24,
		updated_at         TEXT NOT NULL DEFAULT '',
		UNIQUE(parent_id, child_id)
	);

	-- Allowance: team completion participants — tracks which children joined a team chore (Hytte-jzbr)
	CREATE TABLE IF NOT EXISTS allowance_team_completions (
		id            INTEGER PRIMARY KEY,
		completion_id INTEGER NOT NULL REFERENCES allowance_completions(id) ON DELETE CASCADE,
		child_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		joined_at     TEXT NOT NULL DEFAULT '',
		UNIQUE(completion_id, child_id)
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_team_completions_child ON allowance_team_completions(child_id);

	-- Allowance: savings goals set for a child (Hytte-g1gs)
	CREATE TABLE IF NOT EXISTS allowance_savings_goals (
		id             INTEGER PRIMARY KEY,
		parent_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		child_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name           TEXT NOT NULL DEFAULT '',
		target_amount  REAL NOT NULL DEFAULT 0,
		current_amount REAL NOT NULL DEFAULT 0,
		currency       TEXT NOT NULL DEFAULT 'NOK',
		deadline       TEXT,
		created_at     TEXT NOT NULL DEFAULT '',
		updated_at     TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_allowance_savings_goals_child ON allowance_savings_goals(child_id);
	CREATE INDEX IF NOT EXISTS idx_allowance_savings_goals_parent ON allowance_savings_goals(parent_id);

	-- Allowance bingo: weekly 3x3 bingo cards for children (Hytte-403b)
	CREATE TABLE IF NOT EXISTS allowance_bingo_cards (
		id              INTEGER PRIMARY KEY,
		child_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		parent_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_start      TEXT NOT NULL,              -- YYYY-MM-DD (Monday)
		cells           TEXT NOT NULL DEFAULT '[]', -- JSON array of AllowanceBingoCell
		completed_lines INTEGER NOT NULL DEFAULT 0, -- bitmask: bit i set when line i is complete (0-7)
		full_card       INTEGER NOT NULL DEFAULT 0, -- 1 when all 9 cells are complete
		bonus_earned    REAL NOT NULL DEFAULT 0,    -- total NOK awarded for bingo lines + jackpot
		created_at      TEXT NOT NULL DEFAULT '',
		updated_at      TEXT NOT NULL DEFAULT '',
		UNIQUE(child_id, week_start)
	);

	-- Addresses and keys of the media server's apps; config is encrypted JSON.
	CREATE TABLE IF NOT EXISTS media_settings (
		name       TEXT PRIMARY KEY,
		config     TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT ''
	);

	-- Hytte's own copy of the Plex history; detail (who and what) is encrypted JSON.
	CREATE TABLE IF NOT EXISTS media_watched (
		viewed_at  INTEGER NOT NULL,
		account_id INTEGER NOT NULL,
		rating_key TEXT NOT NULL,
		detail     TEXT NOT NULL,
		PRIMARY KEY (viewed_at, account_id, rating_key)
	);

	-- Single socks looking for a partner. Pictures and descriptions are encrypted.
	CREATE TABLE IF NOT EXISTS sock_photos (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		state      TEXT NOT NULL,
		picture    TEXT NOT NULL,
		started_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS socks (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		photo_id    INTEGER NOT NULL,
		state       TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		picture     TEXT NOT NULL,
		box         TEXT NOT NULL DEFAULT '',
		partner_id  INTEGER NOT NULL DEFAULT 0,
		sure        INTEGER NOT NULL DEFAULT 0,
		added_at    TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_socks_user_state ON socks(user_id, state);

	CREATE TABLE IF NOT EXISTS netatmo_oauth_tokens (
		user_id       INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		access_token  TEXT NOT NULL,
		refresh_token TEXT NOT NULL,
		expiry        TEXT NOT NULL DEFAULT '',
		updated_at    TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS netatmo_readings (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		timestamp   TEXT NOT NULL,
		module_type TEXT NOT NULL,
		metric      TEXT NOT NULL,
		value       REAL NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_netatmo_readings_user_ts ON netatmo_readings(user_id, timestamp);

	-- Work hours: daily time tracking with flex pool calculation.
	CREATE TABLE IF NOT EXISTS work_days (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		date       TEXT NOT NULL,               -- YYYY-MM-DD
		lunch      INTEGER NOT NULL DEFAULT 0,  -- 1 = deduct lunch_minutes
		notes      TEXT NOT NULL DEFAULT '',    -- encrypted
		created_at TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, date)                   -- also serves as the (user_id, date) index
	);

	CREATE TABLE IF NOT EXISTS work_deduction_presets (
		id              INTEGER PRIMARY KEY,
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name            TEXT NOT NULL,          -- encrypted
		default_minutes INTEGER NOT NULL DEFAULT 15,
		icon            TEXT NOT NULL DEFAULT 'clock',
		sort_order      INTEGER NOT NULL DEFAULT 0,
		active          INTEGER NOT NULL DEFAULT 1
	);

	CREATE TABLE IF NOT EXISTS work_sessions (
		id              INTEGER PRIMARY KEY,
		day_id          INTEGER NOT NULL REFERENCES work_days(id) ON DELETE CASCADE,
		start_time      TEXT NOT NULL,               -- HH:MM (24h)
		end_time        TEXT NOT NULL,               -- HH:MM (24h)
		sort_order      INTEGER NOT NULL DEFAULT 0,
		is_internal     INTEGER NOT NULL DEFAULT 0,
		crosses_midnight INTEGER NOT NULL DEFAULT 0, -- end_time falls on the day after start_time
		to_flex         INTEGER NOT NULL DEFAULT 0  -- whole session goes straight to the flex pool, not reported
	);

	CREATE INDEX IF NOT EXISTS idx_work_sessions_day_id ON work_sessions(day_id);

	CREATE TABLE IF NOT EXISTS work_deductions (
		id        INTEGER PRIMARY KEY,
		day_id    INTEGER NOT NULL REFERENCES work_days(id) ON DELETE CASCADE,
		name      TEXT NOT NULL,                -- encrypted; e.g. "Kindergarten"
		minutes   INTEGER NOT NULL,
		preset_id INTEGER REFERENCES work_deduction_presets(id) ON DELETE SET NULL
	);

	CREATE TABLE IF NOT EXISTS work_leave_days (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		date       TEXT NOT NULL,              -- YYYY-MM-DD
		leave_type TEXT NOT NULL,              -- 'vacation', 'sick', 'personal', 'public_holiday'
		note       TEXT NOT NULL DEFAULT '',   -- encrypted
		created_at TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, date)
	);

	-- Persists an in-progress punch-in so state survives page reloads.
	-- At most one open session per user (UNIQUE on user_id).
	CREATE TABLE IF NOT EXISTS work_open_sessions (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		date       TEXT NOT NULL,        -- YYYY-MM-DD (date the punch-in started)
		start_time TEXT NOT NULL,        -- HH:MM (24h)
		punched_at TEXT NOT NULL,        -- RFC3339 timestamp
		UNIQUE(user_id)
	);

	-- Flex pool redemptions: tracks when users redeem accumulated flex time.
	CREATE TABLE IF NOT EXISTS work_flex_redemptions (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		date       TEXT NOT NULL,        -- YYYY-MM-DD
		minutes    INTEGER NOT NULL,     -- minutes redeemed (positive)
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_work_flex_redemptions_user_date ON work_flex_redemptions(user_id, date);

	-- AI prompt templates: editable defaults used by Claude analysis features (Hytte-434x).
	-- prompt_key is the logical identifier ('analysis', 'comparison', 'training_load').
	-- prompt_body stores the instruction text injected into the Claude prompt.
	-- INSERT OR IGNORE on seeding ensures user-customized rows are never overwritten.
	CREATE TABLE IF NOT EXISTS ai_prompts (
		id          INTEGER PRIMARY KEY,
		prompt_key  TEXT NOT NULL UNIQUE,
		prompt_body TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL DEFAULT '',
		updated_at  TEXT NOT NULL DEFAULT ''
	);

	-- Kiosk tokens: long-lived API tokens for unauthenticated kiosk/display clients (Hytte-1mw8).
	-- token_hash is SHA-256 of the raw bearer token (never stored in plaintext).
	-- name is a human-readable label for the token.
	-- config is a JSON blob of kiosk-specific settings (e.g. which widgets to show).
	-- created_by stores the email/ID of the admin who created the token.
	CREATE TABLE IF NOT EXISTS kiosk_tokens (
		id           INTEGER PRIMARY KEY,
		token_hash   TEXT NOT NULL UNIQUE,
		name         TEXT NOT NULL DEFAULT '',
		config       TEXT NOT NULL DEFAULT '{}',
		created_by   TEXT NOT NULL DEFAULT '',
		created_at   TEXT NOT NULL DEFAULT '',
		expires_at   TEXT,
		last_used_at TEXT
	);

	-- Wordfeud local game tracking: multiplayer score tracking + persistence (Hytte-06rd).
	-- Each game stores two player names, running scores, turn indicator, and
	-- a JSON-encoded 15x15 board state.
	CREATE TABLE IF NOT EXISTS wordfeud_games (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		player1     TEXT NOT NULL DEFAULT '',
		player2     TEXT NOT NULL DEFAULT '',
		score1      INTEGER NOT NULL DEFAULT 0,
		score2      INTEGER NOT NULL DEFAULT 0,
		current_turn INTEGER NOT NULL DEFAULT 1,
		board_json  TEXT NOT NULL DEFAULT '[]',
		rack1       TEXT NOT NULL DEFAULT '',
		rack2       TEXT NOT NULL DEFAULT '',
		status      TEXT NOT NULL DEFAULT 'active',
		created_at  TEXT NOT NULL DEFAULT '',
		updated_at  TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_wordfeud_games_user_id ON wordfeud_games(user_id);

	-- Move history for wordfeud games, enabling undo/redo.
	-- board_before stores the full board state before this move was applied.
	CREATE TABLE IF NOT EXISTS wordfeud_moves (
		id            INTEGER PRIMARY KEY,
		game_id       INTEGER NOT NULL REFERENCES wordfeud_games(id) ON DELETE CASCADE,
		move_number   INTEGER NOT NULL,
		player_turn   INTEGER NOT NULL,
		word          TEXT NOT NULL DEFAULT '',
		position      TEXT NOT NULL DEFAULT '',
		direction     TEXT NOT NULL DEFAULT '',
		score         INTEGER NOT NULL DEFAULT 0,
		move_type     TEXT NOT NULL DEFAULT 'move',
		board_before  TEXT NOT NULL DEFAULT '[]',
		score1_before INTEGER NOT NULL DEFAULT 0,
		score2_before INTEGER NOT NULL DEFAULT 0,
		rack1_before  TEXT NOT NULL DEFAULT '',
		rack2_before  TEXT NOT NULL DEFAULT '',
		created_at    TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_wordfeud_moves_game_id_move_num ON wordfeud_moves(game_id, move_number);

	-- Wordfeud League of Honour: the last copy of each user's league group
	-- (encrypted JSON), so the league tab and the notifier don't re-read the
	-- league site on every request.
	CREATE TABLE IF NOT EXISTS wordfeud_league (
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		serie_id   INTEGER NOT NULL DEFAULT 0,
		season     INTEGER NOT NULL DEFAULT 0,
		snapshot   TEXT NOT NULL DEFAULT '',
		fetched_at TEXT NOT NULL DEFAULT ''
	);

	-- League pushes already delivered: kind 'season' (ref '') for a new
	-- season's group, kind 'finished' (ref = Wordfeud game id) for a game
	-- whose result is waiting to be registered.
	CREATE TABLE IF NOT EXISTS wordfeud_league_notified (
		user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		serie_id INTEGER NOT NULL,
		kind     TEXT NOT NULL,
		ref      TEXT NOT NULL DEFAULT '',
		sent_at  TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, serie_id, kind, ref)
	);

	-- Budget: financial accounts owned by a user (Hytte-jas0)
	-- UNIQUE(user_id, id) allows composite FK references from child tables to
	-- enforce that transactions/recurring rules belong to the same user's account.
	CREATE TABLE IF NOT EXISTS budget_accounts (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name         TEXT NOT NULL DEFAULT '',
		type         TEXT NOT NULL DEFAULT 'checking',
		currency     TEXT NOT NULL DEFAULT 'NOK',
		balance      REAL NOT NULL DEFAULT 0,
		icon         TEXT NOT NULL DEFAULT '',
		credit_limit REAL NOT NULL DEFAULT 0,
		UNIQUE(user_id, id)
	);

	CREATE INDEX IF NOT EXISTS idx_budget_accounts_user_id ON budget_accounts(user_id);

	-- Budget: transaction categories (Hytte-jas0)
	-- UNIQUE(user_id, id) allows composite FK references to enforce category ownership.
	CREATE TABLE IF NOT EXISTS budget_categories (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL DEFAULT '',
		group_name TEXT NOT NULL DEFAULT '',
		icon       TEXT NOT NULL DEFAULT '',
		color      TEXT NOT NULL DEFAULT '',
		is_income  INTEGER NOT NULL DEFAULT 0,
		UNIQUE(user_id, id)
	);

	CREATE INDEX IF NOT EXISTS idx_budget_categories_user_id ON budget_categories(user_id);

	-- Budget: individual transactions (Hytte-jas0)
	-- Composite FKs on (user_id, account_id) and (user_id, category_id) ensure
	-- that referenced accounts and categories belong to the same user.
	-- date is required (TEXT NOT NULL, no default); end_date/last_generated are optional (TEXT nullable).
	CREATE TABLE IF NOT EXISTS budget_transactions (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		account_id     INTEGER NOT NULL,
		category_id    INTEGER,
		amount         REAL NOT NULL DEFAULT 0,
		description    TEXT NOT NULL DEFAULT '',
		date           TEXT NOT NULL,
		tags           TEXT NOT NULL DEFAULT '[]',
		is_transfer    INTEGER NOT NULL DEFAULT 0,
		transfer_to_id INTEGER,
		FOREIGN KEY (user_id, account_id)    REFERENCES budget_accounts(user_id, id)    ON DELETE CASCADE,
		FOREIGN KEY (user_id, category_id)   REFERENCES budget_categories(user_id, id)  ON DELETE SET NULL,
		FOREIGN KEY (user_id, transfer_to_id) REFERENCES budget_accounts(user_id, id)   ON DELETE SET NULL
	);

	CREATE INDEX IF NOT EXISTS idx_budget_transactions_user_id ON budget_transactions(user_id);
	CREATE INDEX IF NOT EXISTS idx_budget_transactions_account_id ON budget_transactions(account_id);
	CREATE INDEX IF NOT EXISTS idx_budget_transactions_date ON budget_transactions(date);

	-- Budget: recurring transaction rules (Hytte-jas0)
	-- start_date is required (TEXT NOT NULL); end_date and last_generated are optional (TEXT nullable).
	-- split_type controls how the expense is split (Hytte-lyiw); split_pct is nullable (null = use global split).
	CREATE TABLE IF NOT EXISTS budget_recurring (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		account_id     INTEGER NOT NULL,
		category_id    INTEGER,
		amount         REAL NOT NULL DEFAULT 0,
		description    TEXT NOT NULL DEFAULT '',
		frequency      TEXT NOT NULL DEFAULT 'monthly',
		day_of_month   INTEGER NOT NULL DEFAULT 1,
		start_date     TEXT NOT NULL,
		end_date       TEXT,
		last_generated TEXT,
		active         INTEGER NOT NULL DEFAULT 1,
		split_type     TEXT NOT NULL DEFAULT 'percentage',
		split_pct      REAL,
		FOREIGN KEY (user_id, account_id)  REFERENCES budget_accounts(user_id, id)   ON DELETE CASCADE,
		FOREIGN KEY (user_id, category_id) REFERENCES budget_categories(user_id, id) ON DELETE SET NULL
	);

	CREATE INDEX IF NOT EXISTS idx_budget_recurring_user_id ON budget_recurring(user_id);

	-- Budget: variable bills — named expense groups that vary month-to-month (Hytte-1gh8)
	-- recurring_id optionally links to a budget_recurring rule (e.g. a fixed monthly standing order
	-- that this variable bill refines with sub-items).
	CREATE TABLE IF NOT EXISTS budget_variable_bills (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name           TEXT NOT NULL DEFAULT '',
		-- recurring_id ownership (same user_id) is enforced in Create/Update application logic.
		recurring_id   INTEGER REFERENCES budget_recurring(id) ON DELETE SET NULL,
		credit_card_id TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_budget_variable_bills_user_id ON budget_variable_bills(user_id);
	-- credit_card_id indexes are created after the migration adds the column to existing databases.

	-- Budget: variable bill sub-entries per month (Hytte-1gh8)
	-- Each row is one line-item (sub_name + amount) under a variable_bill for a given YYYY-MM month.
	-- Setting entries for a month replaces all previous entries for that month.
	CREATE TABLE IF NOT EXISTS budget_variable_entries (
		id          INTEGER PRIMARY KEY,
		variable_id INTEGER NOT NULL REFERENCES budget_variable_bills(id) ON DELETE CASCADE,
		month       TEXT NOT NULL,
		sub_name    TEXT NOT NULL DEFAULT '',
		amount      REAL NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_budget_variable_entries_variable_month ON budget_variable_entries(variable_id, month);

	-- Budget: per-category spending limits (Hytte-mr7t)
	-- effective_from is YYYY-MM-DD (first day of month). Multiple limits per
	-- category are supported to allow changing the budget over time; queries
	-- pick the latest limit whose effective_from <= the requested month.
	CREATE TABLE IF NOT EXISTS budget_limits (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		category_id    INTEGER NOT NULL,
		amount         REAL NOT NULL DEFAULT 0,
		period         TEXT NOT NULL DEFAULT 'monthly',
		effective_from TEXT NOT NULL CHECK (
		length(effective_from) = 10 AND
		effective_from GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-01'
	),
		UNIQUE(user_id, category_id, effective_from),
		FOREIGN KEY (user_id, category_id) REFERENCES budget_categories(user_id, id) ON DELETE CASCADE
	);

	-- Budget: loans and mortgages (Hytte-am9i)
	CREATE TABLE IF NOT EXISTS budget_loans (
		id               INTEGER PRIMARY KEY,
		user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name             TEXT NOT NULL DEFAULT '',
		principal        REAL NOT NULL DEFAULT 0,
		current_balance  REAL NOT NULL DEFAULT 0,
		annual_rate      REAL NOT NULL DEFAULT 0,
		monthly_payment  REAL NOT NULL DEFAULT 0,
		start_date         TEXT NOT NULL,
		first_payment_date TEXT NOT NULL DEFAULT '',
		term_months        INTEGER NOT NULL DEFAULT 0,
		payment_day        INTEGER NOT NULL DEFAULT 1,
		property_value   REAL NOT NULL DEFAULT 0,
		property_name    TEXT NOT NULL DEFAULT '',
		notes            TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_budget_loans_user_id ON budget_loans(user_id);

	-- Budget: loan rate change history (tracks variable-rate periods)
	CREATE TABLE IF NOT EXISTS budget_loan_rate_changes (
		id             INTEGER PRIMARY KEY,
		loan_id        INTEGER NOT NULL REFERENCES budget_loans(id) ON DELETE CASCADE,
		effective_date TEXT NOT NULL,
		annual_rate    REAL NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_budget_loan_rates_loan ON budget_loan_rate_changes(loan_id, effective_date);

	-- Salary: per-user salary configuration (Hytte-6y0o)
	-- Multiple rows per user are supported to track changes over time.
	-- GetConfig returns the latest config (highest effective_from) for the user.
	-- To look up config for a specific past month, use WHERE effective_from <= month ORDER BY effective_from DESC LIMIT 1.
	CREATE TABLE IF NOT EXISTS salary_config (
		id                   INTEGER PRIMARY KEY,
		user_id              INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		base_salary          REAL NOT NULL DEFAULT 0,
		hourly_rate          REAL NOT NULL DEFAULT 0,
		internal_hourly_rate REAL NOT NULL DEFAULT 0,
		standard_hours       REAL NOT NULL DEFAULT 7.5,
		currency             TEXT NOT NULL DEFAULT 'NOK',
		effective_from       TEXT NOT NULL,               -- YYYY-MM-DD
		UNIQUE(user_id, effective_from)
	);

	-- Salary: progressive commission tiers linked to a salary_config row (Hytte-6y0o)
	-- ceiling = 0 means unbounded (top tier). Default tiers are seeded via
	-- salary.SeedDefaultTiers when a new config is created.
	CREATE TABLE IF NOT EXISTS salary_commission_tiers (
		id        INTEGER PRIMARY KEY,
		config_id INTEGER NOT NULL REFERENCES salary_config(id) ON DELETE CASCADE,
		floor     REAL NOT NULL DEFAULT 0,
		ceiling   REAL NOT NULL DEFAULT 0, -- 0 = unbounded
		rate      REAL NOT NULL DEFAULT 0, -- decimal, e.g. 0.20 for 20%
		UNIQUE(config_id, floor)
	);

	CREATE INDEX IF NOT EXISTS idx_salary_commission_tiers_config_id ON salary_commission_tiers(config_id);

	-- Salary: Norwegian progressive tax brackets per user per year (Hytte-6y0o)
	-- income_to = 0 means unbounded (top bracket).
	CREATE TABLE IF NOT EXISTS salary_tax_brackets (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		year        INTEGER NOT NULL,
		income_from REAL NOT NULL DEFAULT 0,
		income_to   REAL NOT NULL DEFAULT 0, -- 0 = unbounded
		rate        REAL NOT NULL DEFAULT 0  -- decimal, e.g. 0.22 for 22%
	);

	CREATE INDEX IF NOT EXISTS idx_salary_tax_brackets_user_year ON salary_tax_brackets(user_id, year);

	-- Salary: Norwegian trekktabell (withholding table) parameters per user per year (Hytte-2ag0)
	-- Stores the annual tax parameters used to compute accurate monthly tax withholding via the
	-- Norwegian standard formula (minstefradrag, personfradrag, alminnelig skatt, trinnskatt,
	-- trygdeavgift). trinnskatt_json holds a JSON array of {income_from, rate} objects.
	CREATE TABLE IF NOT EXISTS salary_trekktabell_params (
		id                    INTEGER PRIMARY KEY,
		user_id               INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		year                  INTEGER NOT NULL,
		minstefradrag_rate    REAL NOT NULL DEFAULT 0.46,
		minstefradrag_min     REAL NOT NULL DEFAULT 31800,
		minstefradrag_max     REAL NOT NULL DEFAULT 104450,
		personfradrag         REAL NOT NULL DEFAULT 108550,
		alminnelig_skatt_rate REAL NOT NULL DEFAULT 0.22,
		trygdeavgift          REAL NOT NULL DEFAULT 0.079,
		trinnskatt_json       TEXT NOT NULL DEFAULT '[]',
		UNIQUE(user_id, year)
	);

	CREATE INDEX IF NOT EXISTS idx_salary_trekktabell_params_user_year ON salary_trekktabell_params(user_id, year);

	-- Salary: monthly salary records (Hytte-6y0o)
	-- is_estimate = 1 while the record is a projection; 0 once confirmed.
	-- UNIQUE(user_id, month) ensures one record per calendar month per user.
	CREATE TABLE IF NOT EXISTS salary_records (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		month          TEXT NOT NULL,               -- YYYY-MM
		working_days   INTEGER NOT NULL DEFAULT 0,
		hours_worked   REAL NOT NULL DEFAULT 0,
		billable_hours REAL NOT NULL DEFAULT 0,
		internal_hours REAL NOT NULL DEFAULT 0,
		base_amount    REAL NOT NULL DEFAULT 0,
		commission     REAL NOT NULL DEFAULT 0,
		gross          REAL NOT NULL DEFAULT 0,
		tax            REAL NOT NULL DEFAULT 0,
		net            REAL NOT NULL DEFAULT 0,
		vacation_days  INTEGER NOT NULL DEFAULT 0,
		sick_days      INTEGER NOT NULL DEFAULT 0,
		is_estimate    INTEGER NOT NULL DEFAULT 1,
		UNIQUE(user_id, month)
	);

	CREATE TABLE IF NOT EXISTS credit_card_groups (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL,
		sort_order INTEGER NOT NULL DEFAULT 0,
		UNIQUE(user_id, id)
	);

	CREATE TABLE IF NOT EXISTS credit_card_transactions (
		id                    INTEGER PRIMARY KEY,
		user_id               INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		credit_card_id        TEXT NOT NULL DEFAULT '',
		transaksjonsdato      TEXT NOT NULL DEFAULT '',
		bokforingsdato        TEXT NOT NULL DEFAULT '',
		beskrivelse           TEXT NOT NULL DEFAULT '',
		mottakers_kontonummer TEXT NOT NULL DEFAULT '',
		kid                   TEXT NOT NULL DEFAULT '',
		belop                 REAL NOT NULL DEFAULT 0,
		belop_i_valuta        REAL NOT NULL DEFAULT 0,
		utsatt                INTEGER NOT NULL DEFAULT 0,
		utsatt_periode        TEXT NOT NULL DEFAULT '',
		utlopsdato            TEXT NOT NULL DEFAULT '',
		is_pending            INTEGER NOT NULL DEFAULT 0,
		is_innbetaling        INTEGER NOT NULL DEFAULT 0,
		group_id              INTEGER,
		imported_at           TEXT NOT NULL DEFAULT '',
		deferred_to_next_month INTEGER NOT NULL DEFAULT 0,
		FOREIGN KEY (user_id, group_id) REFERENCES credit_card_groups(user_id, id) ON DELETE SET NULL
	);

	CREATE TABLE IF NOT EXISTS merchant_group_rules (
		id               INTEGER PRIMARY KEY,
		user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		merchant_pattern TEXT NOT NULL,
		group_id         INTEGER NOT NULL,
		FOREIGN KEY (user_id, group_id) REFERENCES credit_card_groups(user_id, id) ON DELETE CASCADE
	);

	CREATE INDEX IF NOT EXISTS idx_credit_card_groups_user_id ON credit_card_groups(user_id);
	CREATE INDEX IF NOT EXISTS idx_credit_card_transactions_user_id ON credit_card_transactions(user_id);
	CREATE INDEX IF NOT EXISTS idx_credit_card_transactions_group_id ON credit_card_transactions(group_id);
	CREATE INDEX IF NOT EXISTS idx_credit_card_transactions_user_card_date ON credit_card_transactions(user_id, credit_card_id, transaksjonsdato);
	CREATE INDEX IF NOT EXISTS idx_merchant_group_rules_user_id ON merchant_group_rules(user_id);
	CREATE INDEX IF NOT EXISTS idx_merchant_group_rules_group_id ON merchant_group_rules(group_id);

	CREATE TABLE IF NOT EXISTS credit_card_opening_balances (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		credit_card_id TEXT NOT NULL,
		month          TEXT NOT NULL,
		balance        REAL NOT NULL DEFAULT 0,
		UNIQUE(user_id, credit_card_id, month)
	);

	-- Stride: AI running coach — race calendar, weekly plans, notes, evaluations (Hytte-mzyo)
	CREATE TABLE IF NOT EXISTS stride_races (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name        TEXT NOT NULL,
		date        TEXT NOT NULL,
		distance_m  REAL NOT NULL,
		target_time INTEGER,
		priority    TEXT NOT NULL DEFAULT 'B',
		notes       TEXT NOT NULL DEFAULT '',
		result_time INTEGER,
		created_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_stride_races_user_date ON stride_races(user_id, date);

	-- stride_workouts is the user's workout library: reusable session
	-- definitions the Stride coach draws from when generating weekly plans,
	-- created manually or through the AI workout chat. Structure/prose fields
	-- (name, warmup, main_set, cooldown, strides, target_hr_cap, description)
	-- are AES-encrypted; type/source/rating/usage stay queryable. is_reference
	-- pins the one weekly benchmark session the coach must always include.
	CREATE TABLE IF NOT EXISTS stride_workouts (
		id            INTEGER PRIMARY KEY,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name          TEXT NOT NULL,
		workout_type  TEXT NOT NULL DEFAULT '',
		warmup        TEXT NOT NULL DEFAULT '',
		main_set      TEXT NOT NULL DEFAULT '',
		cooldown      TEXT NOT NULL DEFAULT '',
		strides       TEXT NOT NULL DEFAULT '',
		target_hr_cap TEXT NOT NULL DEFAULT '',
		description   TEXT NOT NULL DEFAULT '',
		source        TEXT NOT NULL DEFAULT 'manual',
		rating        INTEGER NOT NULL DEFAULT 0,
		times_used    INTEGER NOT NULL DEFAULT 0,
		last_used_at  TEXT,
		is_reference  INTEGER NOT NULL DEFAULT 0,
		archived      INTEGER NOT NULL DEFAULT 0,
		created_at    TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_stride_workouts_user ON stride_workouts(user_id, archived);

	-- stride_workout_blocks maps a library workout to the training blocks it
	-- suits (base/build/peak/taper) — many-to-many, since one session can fit
	-- several blocks.
	CREATE TABLE IF NOT EXISTS stride_workout_blocks (
		workout_id INTEGER NOT NULL REFERENCES stride_workouts(id) ON DELETE CASCADE,
		block      TEXT NOT NULL,
		UNIQUE(workout_id, block)
	);

	-- race_predictions stores one AI/formula prediction snapshot per refresh
	-- (weekly cron before the Stride plan, or a manual refresh). Snapshots are
	-- append-only so the prediction has a trend instead of a single mutable
	-- number that jumps when a workout ages out of a window. predictions_json,
	-- rationale and inputs_json are AES-encrypted (AI-authored prose + derived
	-- training data); method and created_at stay queryable.
	CREATE TABLE IF NOT EXISTS race_predictions (
		id               INTEGER PRIMARY KEY,
		user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at       TEXT NOT NULL,
		method           TEXT NOT NULL DEFAULT '',
		predictions_json TEXT NOT NULL,
		rationale        TEXT NOT NULL DEFAULT '',
		inputs_json      TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_race_predictions_user_created ON race_predictions(user_id, created_at);

	CREATE TABLE IF NOT EXISTS stride_plans (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_start  TEXT NOT NULL,
		week_end    TEXT NOT NULL,
		phase       TEXT NOT NULL DEFAULT '',
		plan_json   TEXT NOT NULL,
		prompt      TEXT NOT NULL DEFAULT '',
		response    TEXT NOT NULL DEFAULT '',
		model           TEXT NOT NULL DEFAULT '',
		chat_session_id TEXT NOT NULL DEFAULT '',
		chat_session_msg_floor INTEGER NOT NULL DEFAULT 0,
		created_at      TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, week_start),
		UNIQUE(user_id, id)
	);

	CREATE INDEX IF NOT EXISTS idx_stride_plans_user_week ON stride_plans(user_id, week_start);

	CREATE TABLE IF NOT EXISTS stride_notes (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		plan_id     INTEGER REFERENCES stride_plans(id) ON DELETE SET NULL,
		content     TEXT NOT NULL,
		target_date TEXT NOT NULL DEFAULT '',
		consumed_at TEXT,
		consumed_by TEXT,
		scope       TEXT NOT NULL DEFAULT 'any',
		created_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_stride_notes_user ON stride_notes(user_id, created_at);

	CREATE TABLE IF NOT EXISTS stride_evaluations (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		plan_id     INTEGER NOT NULL REFERENCES stride_plans(id) ON DELETE CASCADE,
		workout_id  INTEGER REFERENCES workouts(id) ON DELETE SET NULL,
		eval_json   TEXT NOT NULL,
		created_at  TEXT NOT NULL DEFAULT '',
		FOREIGN KEY (user_id, plan_id) REFERENCES stride_plans(user_id, id)
	);

	CREATE INDEX IF NOT EXISTS idx_stride_evaluations_plan ON stride_evaluations(plan_id);

	-- Stride chat: per-plan coaching conversation messages (Hytte-78qv)
	CREATE TABLE IF NOT EXISTS stride_chat_messages (
		id            INTEGER PRIMARY KEY,
		plan_id       INTEGER NOT NULL REFERENCES stride_plans(id) ON DELETE CASCADE,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		role          TEXT NOT NULL DEFAULT '',
		content       TEXT NOT NULL DEFAULT '',
		plan_modified INTEGER NOT NULL DEFAULT 0,
		created_at    TEXT NOT NULL DEFAULT '',
		FOREIGN KEY (user_id, plan_id) REFERENCES stride_plans(user_id, id)
	);

	CREATE INDEX IF NOT EXISTS idx_stride_chat_messages_plan ON stride_chat_messages(plan_id);

	-- Stride per-evaluation coach threads (Hytte-sevc). Keyed by workout id
	-- (or plan+eval_date for rest/missed evaluations), NOT the evaluation row
	-- id: re-evaluations delete and reinsert stride_evaluations rows and the
	-- conversation must survive that.
	CREATE TABLE IF NOT EXISTS stride_eval_messages (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		plan_id      INTEGER NOT NULL,
		workout_id   INTEGER,
		eval_date    TEXT NOT NULL DEFAULT '',
		role         TEXT NOT NULL CHECK (role IN ('user', 'coach')),
		content      TEXT NOT NULL DEFAULT '',
		eval_revised INTEGER NOT NULL DEFAULT 0,
		created_at   TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_stride_eval_messages_workout ON stride_eval_messages(user_id, workout_id);
	CREATE INDEX IF NOT EXISTS idx_stride_eval_messages_date ON stride_eval_messages(user_id, plan_id, eval_date);

	-- Stride macro plan (Hytte-ifjr2): the long-horizon (26-week) training
	-- block that the weekly 7-day stride_plans pipeline materialises from.
	-- One row per generated block; superseded blocks are kept for history.
	-- goal_json, periodisation_json, prompt and response are AI-authored and
	-- AES-encrypted; the dates, status and provenance columns stay queryable.
	CREATE TABLE IF NOT EXISTS stride_macro_plans (
		id                 INTEGER PRIMARY KEY,
		user_id            INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		start_week         TEXT NOT NULL,
		end_week           TEXT NOT NULL,
		status             TEXT NOT NULL DEFAULT 'active',
		stale_reason       TEXT NOT NULL DEFAULT '',
		goal_json          TEXT NOT NULL DEFAULT '',
		periodisation_json TEXT NOT NULL DEFAULT '',
		prompt             TEXT NOT NULL DEFAULT '',
		response           TEXT NOT NULL DEFAULT '',
		model              TEXT NOT NULL DEFAULT '',
		generated_by       TEXT NOT NULL DEFAULT 'scheduled',
		previous_plan_id   INTEGER REFERENCES stride_macro_plans(id) ON DELETE SET NULL,
		created_at         TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_stride_macro_plans_user_status ON stride_macro_plans(user_id, status);

	-- Only one *active* block may start on a given Monday. The uniqueness is a
	-- partial index rather than a table-level UNIQUE(user_id, start_week) so
	-- Regenerate works: demoting the current block to 'superseded' frees its
	-- Monday slot for the replacement, and the superseded rows (plus their goal
	-- history) stay put instead of having to be deleted to make room. That
	-- demotion happens inside CreateMacroPlan's own transaction (see
	-- previous_plan_id), so the handover is atomic — a failed regenerate never
	-- leaves a user with no active block.
	CREATE UNIQUE INDEX IF NOT EXISTS idx_stride_macro_plans_active_start
		ON stride_macro_plans(user_id, start_week) WHERE status = 'active';

	-- stride_macro_weeks holds one row per week of a macro plan: the phase,
	-- load level and volume targets the weekly generator turns into an actual
	-- 7-day plan. key_sessions_json and intent are AI-authored prose/blobs and
	-- encrypted; phase/load_level/status/targets stay queryable so the UI can
	-- render the block timeline without decrypting every row.
	CREATE TABLE IF NOT EXISTS stride_macro_weeks (
		id                INTEGER PRIMARY KEY,
		macro_plan_id     INTEGER NOT NULL REFERENCES stride_macro_plans(id) ON DELETE CASCADE,
		user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_start        TEXT NOT NULL,
		seq               INTEGER NOT NULL DEFAULT 0,
		phase             TEXT NOT NULL DEFAULT '',
		mesocycle         TEXT NOT NULL DEFAULT '',
		load_level        TEXT NOT NULL DEFAULT 'normal',
		target_km         REAL NOT NULL DEFAULT 0,
		target_sessions   INTEGER NOT NULL DEFAULT 0,
		race_id           INTEGER REFERENCES stride_races(id) ON DELETE SET NULL,
		key_sessions_json TEXT NOT NULL DEFAULT '',
		intent            TEXT NOT NULL DEFAULT '',
		status            TEXT NOT NULL DEFAULT 'planned',
		UNIQUE(macro_plan_id, week_start)
	);

	CREATE INDEX IF NOT EXISTS idx_stride_macro_weeks_user_week ON stride_macro_weeks(user_id, week_start);

	-- stride_goal_revisions is an append-only log of the macro plan's goal.
	-- The weekly job auto-applies drift within +/-3% and records why; larger
	-- changes are proposed and only land here once accepted. Never updated in
	-- place — the history is what makes the goal "adjustable weekly" auditable.
	CREATE TABLE IF NOT EXISTS stride_goal_revisions (
		id            INTEGER PRIMARY KEY,
		macro_plan_id INTEGER NOT NULL REFERENCES stride_macro_plans(id) ON DELETE CASCADE,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		week_start    TEXT NOT NULL,
		goal_json     TEXT NOT NULL DEFAULT '',
		reason        TEXT NOT NULL DEFAULT '',
		source        TEXT NOT NULL DEFAULT 'weekly',
		created_at    TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_stride_goal_revisions_plan ON stride_goal_revisions(macro_plan_id, created_at);

	-- Vault: encrypted personal file storage (Hytte-r43)
	CREATE TABLE IF NOT EXISTS vault_files (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		filename     TEXT NOT NULL DEFAULT '',
		mime_type    TEXT NOT NULL DEFAULT '',
		size_bytes   INTEGER NOT NULL DEFAULT 0,
		folder       TEXT NOT NULL DEFAULT '',
		access       TEXT NOT NULL DEFAULT 'private',
		created_at   TEXT NOT NULL DEFAULT '',
		updated_at   TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_vault_files_user_id ON vault_files(user_id);
	CREATE INDEX IF NOT EXISTS idx_vault_files_user_folder ON vault_files(user_id, folder);

	CREATE TABLE IF NOT EXISTS vault_file_tags (
		file_id INTEGER NOT NULL REFERENCES vault_files(id) ON DELETE CASCADE,
		tag     TEXT NOT NULL,
		PRIMARY KEY (file_id, tag)
	);

	CREATE INDEX IF NOT EXISTS idx_vault_file_tags_tag ON vault_file_tags(tag);

	-- Google OAuth tokens for Calendar API and other Google integrations.
	-- Access and refresh tokens are encrypted at rest via internal/encryption.
	CREATE TABLE IF NOT EXISTS google_tokens (
		user_id       INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		access_token  TEXT NOT NULL,
		refresh_token TEXT NOT NULL,
		token_type    TEXT NOT NULL DEFAULT 'Bearer',
		expiry        TEXT NOT NULL DEFAULT '',
		scopes        TEXT NOT NULL DEFAULT '',
		updated_at    TEXT NOT NULL DEFAULT ''
	);

	-- Cached Google Calendar events for incremental sync (Hytte-w6p2).
	-- Title, description, and location are encrypted at rest.
	CREATE TABLE IF NOT EXISTS calendar_events (
		id          TEXT NOT NULL,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		calendar_id TEXT NOT NULL,
		title       TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		location    TEXT NOT NULL DEFAULT '',
		start_time  TEXT NOT NULL,
		end_time    TEXT NOT NULL,
		all_day     INTEGER NOT NULL DEFAULT 0,
		status      TEXT NOT NULL DEFAULT '',
		color       TEXT NOT NULL DEFAULT '',
		updated_at  TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (id, user_id, calendar_id)
	);

	CREATE INDEX IF NOT EXISTS idx_calendar_events_user_time
		ON calendar_events(user_id, start_time, end_time);

	-- Per-user sync state for Google Calendar incremental sync (Hytte-w6p2).
	CREATE TABLE IF NOT EXISTS calendar_sync_state (
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		calendar_id TEXT NOT NULL,
		sync_token  TEXT NOT NULL DEFAULT '',
		synced_at   TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, calendar_id)
	);

	-- Grocery list items (Hytte-euvr).
	CREATE TABLE IF NOT EXISTS grocery_items (
		id              INTEGER PRIMARY KEY,
		household_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		content         TEXT NOT NULL DEFAULT '',
		original_text   TEXT NOT NULL DEFAULT '',
		source_language TEXT NOT NULL DEFAULT '',
		checked         INTEGER NOT NULL DEFAULT 0,
		sort_order      INTEGER NOT NULL DEFAULT 0,
		added_by        INTEGER NOT NULL REFERENCES users(id),
		created_at      TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_grocery_items_household ON grocery_items(household_id);

	-- Homework helper tables (Hytte-bn5m).
	CREATE TABLE IF NOT EXISTS kids_homework_profiles (
		id                 INTEGER PRIMARY KEY,
		kid_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		age                INTEGER NOT NULL DEFAULT 0,
		grade_level        TEXT NOT NULL DEFAULT '',
		subjects           TEXT NOT NULL DEFAULT '[]',
		preferred_language TEXT NOT NULL DEFAULT '',
		school_name        TEXT NOT NULL DEFAULT '',
		current_topics     TEXT NOT NULL DEFAULT '[]',
		created_at         TEXT NOT NULL DEFAULT '',
		updated_at         TEXT NOT NULL DEFAULT '',
		UNIQUE(kid_id)
	);

	CREATE TABLE IF NOT EXISTS homework_conversations (
		id         INTEGER PRIMARY KEY,
		kid_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		subject    TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_homework_conversations_kid ON homework_conversations(kid_id);

	CREATE TABLE IF NOT EXISTS homework_messages (
		id              INTEGER PRIMARY KEY,
		conversation_id INTEGER NOT NULL REFERENCES homework_conversations(id) ON DELETE CASCADE,
		role            TEXT NOT NULL DEFAULT '',
		content         TEXT NOT NULL DEFAULT '',
		help_level      TEXT NOT NULL DEFAULT '' CHECK (help_level IN ('', 'hint', 'explain', 'walkthrough', 'answer')),
		image_path      TEXT NOT NULL DEFAULT '',
		created_at      TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_homework_messages_conversation ON homework_messages(conversation_id);

	-- Regnemester math game tables (Hytte-rh4h).
	CREATE TABLE IF NOT EXISTS math_sessions (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		mode           TEXT NOT NULL DEFAULT '',
		started_at     TEXT NOT NULL DEFAULT '',
		ended_at       TEXT NOT NULL DEFAULT '',
		score_num      INTEGER NOT NULL DEFAULT 0,
		duration_ms    INTEGER NOT NULL DEFAULT 0,
		total_correct  INTEGER NOT NULL DEFAULT 0,
		total_wrong    INTEGER NOT NULL DEFAULT 0,
		meta           TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_math_sessions_user_started ON math_sessions(user_id, started_at);

	CREATE TABLE IF NOT EXISTS math_attempts (
		id              INTEGER PRIMARY KEY,
		session_id      INTEGER NOT NULL REFERENCES math_sessions(id) ON DELETE CASCADE,
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		fact_a          INTEGER NOT NULL,
		fact_b          INTEGER NOT NULL,
		op              TEXT NOT NULL CHECK(op IN ('*','/')),
		expected_answer INTEGER NOT NULL,
		user_answer     INTEGER NOT NULL,
		is_correct      INTEGER NOT NULL DEFAULT 0,
		response_ms     INTEGER NOT NULL DEFAULT 0,
		created_at      TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_math_attempts_user_fact ON math_attempts(user_id, fact_a, fact_b, op);
	CREATE INDEX IF NOT EXISTS idx_math_attempts_session ON math_attempts(session_id);

	CREATE TABLE IF NOT EXISTS math_achievements (
		id          INTEGER PRIMARY KEY,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		code        TEXT NOT NULL,
		unlocked_at TEXT NOT NULL DEFAULT '',
		session_id  INTEGER REFERENCES math_sessions(id) ON DELETE SET NULL,
		meta        TEXT NOT NULL DEFAULT '',
		UNIQUE(user_id, code)
	);

	CREATE TABLE IF NOT EXISTS suggestions (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id         INTEGER NOT NULL,
		generated_at    TIMESTAMP NOT NULL,
		page_slug       TEXT NOT NULL,
		source          TEXT NOT NULL,
		type            TEXT NOT NULL,
		size            TEXT NOT NULL,
		title           TEXT NOT NULL,
		body_enc        TEXT NOT NULL,
		status          TEXT NOT NULL,
		feedback_enc    TEXT,
		plan_enc        TEXT,
		bead_id         TEXT,
		rejected_at     TIMESTAMP,
		planned_at      TIMESTAMP,
		bead_created_at TIMESTAMP,
		FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
	);
	CREATE INDEX IF NOT EXISTS idx_suggestions_user_status ON suggestions(user_id, status);
	CREATE INDEX IF NOT EXISTS idx_suggestions_page_slug ON suggestions(page_slug);

	CREATE TABLE IF NOT EXISTS suggestion_page_settings (
		page_slug        TEXT PRIMARY KEY,
		rotation_enabled INTEGER NOT NULL DEFAULT 1,
		updated_at       TIMESTAMP NOT NULL
	);

	CREATE TABLE IF NOT EXISTS suggestion_runs (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id     INTEGER NOT NULL,
		started_at  TIMESTAMP NOT NULL,
		finished_at TIMESTAMP,
		trigger     TEXT NOT NULL CHECK(trigger IN ('manual','scheduled')),
		page_slugs  TEXT NOT NULL DEFAULT '',
		generated   INTEGER NOT NULL DEFAULT 0,
		errors      INTEGER NOT NULL DEFAULT 0,
		cost_usd    REAL NOT NULL DEFAULT 0,
		FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
	);
	CREATE INDEX IF NOT EXISTS idx_suggestion_runs_user_started ON suggestion_runs(user_id, started_at DESC);
	CREATE INDEX IF NOT EXISTS idx_suggestion_runs_user_inflight ON suggestion_runs(user_id) WHERE finished_at IS NULL;

	-- Per-workout context entered by the user (Hytte-vj5h): surface, run type,
	-- HR data source, free-text feel notes, and a structured speed plan.
	-- feel_notes and speed_plan: empty strings are stored as-is (no data);
	-- non-empty values are stored as enc:... ciphertext (AES-256-GCM via
	-- EncryptField). speed_plan is encrypted JSON when non-empty.
	CREATE TABLE IF NOT EXISTS workout_context (
		workout_id   INTEGER PRIMARY KEY REFERENCES workouts(id) ON DELETE CASCADE,
		surface      TEXT NOT NULL DEFAULT '',
		run_type     TEXT NOT NULL DEFAULT '',
		hr_source    TEXT NOT NULL DEFAULT '',
		feel_notes   TEXT NOT NULL DEFAULT '',
		speed_plan   TEXT NOT NULL DEFAULT '',
		completed_at TEXT NOT NULL DEFAULT ''
	);

	-- Tasks (Hytte-u49p): lightweight task list with optional notes/tags.
	-- title_enc, body_enc, label_enc, content_enc are AES-256-GCM ciphertext.
	CREATE TABLE IF NOT EXISTS tasks (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		title_enc     TEXT NOT NULL,
		body_enc      TEXT NOT NULL DEFAULT '',
		archived      INTEGER NOT NULL DEFAULT 0,
		created_at    TIMESTAMP NOT NULL,
		updated_at    TIMESTAMP NOT NULL,
		archived_at   TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_tasks_user_archived ON tasks(user_id, archived);

	CREATE TABLE IF NOT EXISTS task_tags (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		label_enc  TEXT NOT NULL,
		label_hmac TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_task_tags_user_label_hmac ON task_tags(user_id, label_hmac) WHERE label_hmac != '';

	CREATE TABLE IF NOT EXISTS task_tag_assignments (
		task_id  INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		tag_id   INTEGER NOT NULL REFERENCES task_tags(id) ON DELETE CASCADE,
		PRIMARY KEY (task_id, tag_id)
	);

	CREATE TABLE IF NOT EXISTS task_notes (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		task_id     INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		content_enc TEXT NOT NULL,
		created_at  TIMESTAMP NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_task_notes_task ON task_notes(task_id, created_at);

	-- Pokémon Collection (Hytte-8pzb): per-kid collection of TCG cards with
	-- pricing in EUR (converted to NOK via currency_rates at read time).
	CREATE TABLE IF NOT EXISTS pokemon_sets (
		id            TEXT PRIMARY KEY,
		name          TEXT NOT NULL,
		series        TEXT NOT NULL,
		release_date  TEXT NOT NULL,
		total_cards   INTEGER NOT NULL DEFAULT 0,
		printed_total INTEGER NOT NULL DEFAULT 0,
		symbol_url    TEXT NOT NULL DEFAULT '',
		logo_url      TEXT NOT NULL DEFAULT '',
		synced_at     TIMESTAMP NOT NULL
	);

	CREATE TABLE IF NOT EXISTS pokemon_cards (
		id              TEXT PRIMARY KEY,
		set_id          TEXT NOT NULL REFERENCES pokemon_sets(id) ON DELETE CASCADE,
		name            TEXT NOT NULL,
		collector_no    TEXT NOT NULL,
		rarity          TEXT NOT NULL DEFAULT '',
		image_small_url TEXT NOT NULL DEFAULT '',
		image_large_url TEXT NOT NULL DEFAULT '',
		synced_at       TIMESTAMP NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_pokemon_cards_set ON pokemon_cards(set_id, collector_no);
	CREATE INDEX IF NOT EXISTS idx_pokemon_cards_name ON pokemon_cards(name);

	CREATE TABLE IF NOT EXISTS pokemon_card_variants (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		card_id     TEXT NOT NULL REFERENCES pokemon_cards(id) ON DELETE CASCADE,
		kind        TEXT NOT NULL,
		price_eur   REAL NOT NULL DEFAULT 0,
		price_at    TIMESTAMP,
		UNIQUE(card_id, kind)
	);

	CREATE TABLE IF NOT EXISTS pokemon_collections (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		card_id       TEXT NOT NULL REFERENCES pokemon_cards(id) ON DELETE CASCADE,
		variant_id    INTEGER NOT NULL REFERENCES pokemon_card_variants(id) ON DELETE CASCADE,
		quantity      INTEGER NOT NULL DEFAULT 1,
		condition     TEXT NOT NULL DEFAULT '',
		acquired_at   TIMESTAMP NOT NULL,
		notes_enc     TEXT,
		UNIQUE(user_id, card_id, variant_id)
	);
	CREATE INDEX IF NOT EXISTS idx_pokemon_collections_user ON pokemon_collections(user_id);

	-- currency_rates (Hytte-8pzb): daily reference exchange rates, sourced
	-- from Norges Bank. observed is the observation date (YYYY-MM-DD) reported
	-- by the upstream; fetched_at is the wall clock time of the local upsert.
	CREATE TABLE IF NOT EXISTS currency_rates (
		pair       TEXT NOT NULL,
		rate       REAL NOT NULL,
		observed   TEXT NOT NULL,
		fetched_at TIMESTAMP NOT NULL,
		PRIMARY KEY(pair, observed)
	);

	-- pokemon_scan_jobs (Hytte-cgsl): async scanner queue. The HTTP endpoint
	-- enqueues a row with status='queued' and returns 202 immediately; a
	-- background worker picks it up, runs Claude vision, and writes the
	-- match outcome. Terminal statuses: matched | no_match | failed (set by
	-- the worker), or added | discarded (set later by the resolution flow).
	-- image_path_enc holds the encrypted absolute path to the scan image on
	-- disk; the worker decrypts it to feed Claude's Read tool. image_hash is
	-- the SHA-256 of the raw bytes, used for dedupe in a later bead.
	CREATE TABLE IF NOT EXISTS pokemon_scan_jobs (
		id                  INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		status              TEXT NOT NULL CHECK (status IN ('queued','processing','matched','no_match','failed','added','discarded')),
		image_path_enc      TEXT NOT NULL,
		image_hash          TEXT NOT NULL,
		matched_card_id     TEXT,
		matched_variant_id  INTEGER,
		confidence          REAL,
		claude_response_enc TEXT,
		error_message       TEXT,
		created_at               TIMESTAMP NOT NULL,
		processing_started_at    TIMESTAMP,
		processed_at             TIMESTAMP,
		resolved_at              TIMESTAMP,
		FOREIGN KEY (matched_card_id) REFERENCES pokemon_cards(id) ON DELETE SET NULL
	);
	CREATE INDEX IF NOT EXISTS idx_pokemon_scan_jobs_user_status ON pokemon_scan_jobs(user_id, status);
	CREATE INDEX IF NOT EXISTS idx_pokemon_scan_jobs_queued ON pokemon_scan_jobs(status, created_at) WHERE status = 'queued';

	-- pokemon_scan_pages (Hytte-3zej): parent grouping for a multi-card binder
	-- page upload. One row is inserted per /api/pokemon/scans/page request and
	-- N child pokemon_scan_jobs rows point at it via page_id. expected_count
	-- captures how many cells the client cropped from the page; matched_count
	-- is incremented by the scan worker each time a child job reaches the
	-- 'matched' state, so the UI can render progress without a join.
	-- page_image_path_enc holds the optional encrypted path to the original
	-- page photo (empty when the client only uploads the crops).
	CREATE TABLE IF NOT EXISTS pokemon_scan_pages (
		id                  INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id             INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		page_image_path_enc TEXT NOT NULL DEFAULT '',
		expected_count      INTEGER NOT NULL,
		matched_count       INTEGER NOT NULL DEFAULT 0,
		created_at          TIMESTAMP NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_pokemon_scan_pages_user ON pokemon_scan_pages(user_id, created_at);

	-- family_chat_* (Hytte-0w3d): conversations, members, and messages for the
	-- Family Chat feature. Free-text fields (name, message body, attachment
	-- path) are stored encrypted at rest via internal/encryption.
	CREATE TABLE IF NOT EXISTS family_chat_conversations (
		id              INTEGER PRIMARY KEY,
		name            TEXT NOT NULL DEFAULT '',
		owner_user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		last_message_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_family_chat_conversations_owner ON family_chat_conversations(owner_user_id);

	CREATE TABLE IF NOT EXISTS family_chat_members (
		conversation_id INTEGER NOT NULL REFERENCES family_chat_conversations(id) ON DELETE CASCADE,
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		joined_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		last_read_at    TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (conversation_id, user_id)
	);

	CREATE INDEX IF NOT EXISTS idx_family_chat_members_user ON family_chat_members(user_id);

	CREATE TABLE IF NOT EXISTS family_chat_messages (
		id                INTEGER PRIMARY KEY,
		conversation_id   INTEGER NOT NULL REFERENCES family_chat_conversations(id) ON DELETE CASCADE,
		sender_user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		body              TEXT NOT NULL DEFAULT '',
		attachment_path   TEXT NOT NULL DEFAULT '',
		attachment_mime   TEXT NOT NULL DEFAULT '',
		created_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		edited_at         TEXT,
		deleted_at        TEXT,
		deleted_by        INTEGER REFERENCES users(id) ON DELETE SET NULL,
		meta_json         TEXT
	);

	CREATE INDEX IF NOT EXISTS idx_family_chat_messages_conversation_id ON family_chat_messages(conversation_id, id DESC);

	-- family_chat_message_reactions (Hytte-hp9b): one row per (message, user, emoji).
	-- The composite primary key enforces idempotent add (ON CONFLICT DO NOTHING)
	-- and makes "remove my reaction" an O(1) delete.
	CREATE TABLE IF NOT EXISTS family_chat_message_reactions (
		message_id  INTEGER NOT NULL REFERENCES family_chat_messages(id) ON DELETE CASCADE,
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		emoji       TEXT NOT NULL,
		reacted_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (message_id, user_id, emoji)
	);

	CREATE INDEX IF NOT EXISTS idx_family_chat_message_reactions_message ON family_chat_message_reactions(message_id);

	-- family_chat_calls (Hytte-tjii): records the lifecycle of WebRTC calls
	-- relayed through the SSE signalling hub. call_id is the client-generated
	-- identifier used in the relay URLs (offer/answer/ice/end). SDP and ICE
	-- payloads are NEVER stored — only the call envelope (who started it, when,
	-- and how it ended) so missed-call history can be rendered.
	CREATE TABLE IF NOT EXISTS family_chat_calls (
		id                INTEGER PRIMARY KEY,
		conversation_id   INTEGER NOT NULL REFERENCES family_chat_conversations(id) ON DELETE CASCADE,
		initiator_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		call_id           TEXT NOT NULL,
		started_at        TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		ended_at          TEXT,
		status            TEXT NOT NULL DEFAULT 'ringing',
		kind              TEXT NOT NULL DEFAULT 'voice',
		UNIQUE(conversation_id, call_id)
	);

	CREATE INDEX IF NOT EXISTS idx_family_chat_calls_conversation ON family_chat_calls(conversation_id, id DESC);

	-- family_chat_call_participants (Hytte-70qf): tracks who is currently in a
	-- group (3+ member) call so a joining client can discover the existing
	-- participants to connect to in the WebRTC mesh, and so the call envelope in
	-- family_chat_calls can transition to 'answered'/'ended' as members come and
	-- go. left_at is NULL while the member is in the call and stamped when they
	-- leave. 1:1 calls never write to this table — they keep the legacy single
	-- offer/answer flow.
	CREATE TABLE IF NOT EXISTS family_chat_call_participants (
		conversation_id INTEGER NOT NULL REFERENCES family_chat_conversations(id) ON DELETE CASCADE,
		call_id         TEXT NOT NULL,
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		joined_at       TEXT NOT NULL,
		left_at         TEXT,
		PRIMARY KEY (conversation_id, call_id, user_id)
	);

	CREATE INDEX IF NOT EXISTS idx_family_chat_call_participants_active
		ON family_chat_call_participants(conversation_id, call_id) WHERE left_at IS NULL;

	-- News feed feature. Per-user settings, feedback (for taste learning),
	-- read markers, saved articles, and a cache of LLM relevance scores.
	-- Sensitive free-text fields (keywords, titles, summaries) are encrypted
	-- at rest via encryption.EncryptField.
	CREATE TABLE IF NOT EXISTS news_settings (
		user_id          INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		sources          TEXT NOT NULL DEFAULT '',  -- JSON array of source configs
		block_keywords   TEXT NOT NULL DEFAULT '',  -- encrypted JSON array
		block_categories TEXT NOT NULL DEFAULT '',  -- encrypted JSON array
		hide_paywalled   INTEGER NOT NULL DEFAULT 1,
		llm_scoring      INTEGER NOT NULL DEFAULT 1,
		score_threshold  INTEGER NOT NULL DEFAULT 25,
		layout           TEXT NOT NULL DEFAULT 'timeline',
		updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
	);

	CREATE TABLE IF NOT EXISTS news_feedback (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		article_id TEXT NOT NULL,
		signal     INTEGER NOT NULL DEFAULT 0,  -- 1 = more like this, -1 = less
		title      TEXT NOT NULL DEFAULT '',    -- encrypted
		summary    TEXT NOT NULL DEFAULT '',    -- encrypted
		source     TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (user_id, article_id)
	);

	CREATE TABLE IF NOT EXISTS news_read (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		article_id TEXT NOT NULL,
		read_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (user_id, article_id)
	);

	CREATE INDEX IF NOT EXISTS idx_news_read_user ON news_read(user_id);

	CREATE TABLE IF NOT EXISTS news_saved (
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		article_id   TEXT NOT NULL,
		source       TEXT NOT NULL DEFAULT '',
		source_name  TEXT NOT NULL DEFAULT '',
		title        TEXT NOT NULL DEFAULT '',  -- encrypted
		url          TEXT NOT NULL DEFAULT '',  -- encrypted
		summary      TEXT NOT NULL DEFAULT '',  -- encrypted
		image_url    TEXT NOT NULL DEFAULT '',
		published_at TEXT NOT NULL DEFAULT '',
		saved_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (user_id, article_id)
	);

	CREATE INDEX IF NOT EXISTS idx_news_saved_user ON news_saved(user_id, saved_at DESC);

	-- Kids' wardrobe: profiles, measurement history, categories, items (Hytte-wdrb).
	-- Kid profiles are standalone rows (not linked users) since kindergarten-age
	-- children have no Google account; user_id optionally links one.
	CREATE TABLE IF NOT EXISTS wardrobe_kids (
		id           INTEGER PRIMARY KEY,
		parent_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		user_id      INTEGER REFERENCES users(id) ON DELETE SET NULL,
		name         TEXT NOT NULL DEFAULT '',  -- encrypted
		birthdate    TEXT NOT NULL DEFAULT '',
		avatar_emoji TEXT NOT NULL DEFAULT '',
		created_at   TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_wardrobe_kids_parent ON wardrobe_kids(parent_id);

	CREATE TABLE IF NOT EXISTS wardrobe_measurements (
		id             INTEGER PRIMARY KEY,
		kid_id         INTEGER NOT NULL REFERENCES wardrobe_kids(id) ON DELETE CASCADE,
		measured_at    TEXT NOT NULL DEFAULT '',
		height_cm      REAL NOT NULL DEFAULT 0,
		foot_length_mm REAL NOT NULL DEFAULT 0,
		weight_kg      REAL NOT NULL DEFAULT 0,
		note           TEXT NOT NULL DEFAULT '',  -- encrypted
		created_at     TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_wardrobe_measurements_kid ON wardrobe_measurements(kid_id);

	CREATE TABLE IF NOT EXISTS wardrobe_categories (
		id          INTEGER PRIMARY KEY,
		parent_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name        TEXT NOT NULL DEFAULT '',
		icon        TEXT NOT NULL DEFAULT '',
		size_system TEXT NOT NULL DEFAULT 'clothing' CHECK (size_system IN ('clothing', 'shoe', 'none')),
		target_qty  INTEGER NOT NULL DEFAULT 0,
		sort_order  INTEGER NOT NULL DEFAULT 0,
		created_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_wardrobe_categories_parent ON wardrobe_categories(parent_id);

	CREATE TABLE IF NOT EXISTS wardrobe_items (
		id          INTEGER PRIMARY KEY,
		parent_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		kid_id      INTEGER NOT NULL REFERENCES wardrobe_kids(id) ON DELETE CASCADE,
		category_id INTEGER NOT NULL REFERENCES wardrobe_categories(id),
		name        TEXT NOT NULL DEFAULT '',  -- encrypted
		size_label  TEXT NOT NULL DEFAULT '',
		quantity    INTEGER NOT NULL DEFAULT 1,
		condition   TEXT NOT NULL DEFAULT 'good' CHECK (condition IN ('new', 'good', 'worn')),
		status      TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'too_small', 'stored')),
		location    TEXT NOT NULL DEFAULT 'home' CHECK (location IN ('home', 'kindergarten', 'school', 'cabin', 'other')),
		season      TEXT NOT NULL DEFAULT 'all' CHECK (season IN ('all', 'summer', 'winter')),
		notes       TEXT NOT NULL DEFAULT '',  -- encrypted
		created_at  TEXT NOT NULL DEFAULT '',
		updated_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_wardrobe_items_parent ON wardrobe_items(parent_id);
	CREATE INDEX IF NOT EXISTS idx_wardrobe_items_kid ON wardrobe_items(kid_id);

	-- Grocery offers mirrored daily from the Tjek API behind mattilbud.no
	-- (Hytte-offr). Offer content is public data (plaintext, SQL-filterable);
	-- per-user watchlist keywords are encrypted like news keywords.
	CREATE TABLE IF NOT EXISTS shop_offers (
		id          TEXT PRIMARY KEY,
		dealer_id   TEXT NOT NULL,
		dealer_name TEXT NOT NULL DEFAULT '',
		heading     TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		price       REAL NOT NULL DEFAULT 0,
		pre_price   REAL NOT NULL DEFAULT 0,
		currency    TEXT NOT NULL DEFAULT 'NOK',
		unit_price  REAL NOT NULL DEFAULT 0,
		unit_label  TEXT NOT NULL DEFAULT '',
		image_url   TEXT NOT NULL DEFAULT '',
		run_from    TEXT NOT NULL DEFAULT '',
		run_till    TEXT NOT NULL DEFAULT '',
		fetched_at  TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_shop_offers_dealer ON shop_offers(dealer_id);
	CREATE INDEX IF NOT EXISTS idx_shop_offers_run_till ON shop_offers(run_till);

	CREATE TABLE IF NOT EXISTS offer_watchlist (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		keyword    TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_offer_watchlist_user ON offer_watchlist(user_id);

	-- Offers a user has already been pushed about for a watchlist match, so
	-- the notify pass never alerts twice for the same offer. Rows are removed
	-- alongside their offer by offers.PurgeExpired.
	CREATE TABLE IF NOT EXISTS offer_notifications (
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		offer_id    TEXT NOT NULL,
		notified_at TEXT NOT NULL,
		PRIMARY KEY (user_id, offer_id)
	);

	CREATE INDEX IF NOT EXISTS idx_offer_notifications_offer ON offer_notifications(offer_id);

	-- Race catalog (races.*): races out in the world, shared by all users and
	-- kept current by research/manual edits. Public data, so plaintext and
	-- SQL-filterable. texts holds the translatable fields as JSON keyed by
	-- language ({"nb":{...},"en":{...},"th":{...}}); series is a comma list.
	CREATE TABLE IF NOT EXISTS race_events (
		id             INTEGER PRIMARY KEY,
		slug           TEXT NOT NULL UNIQUE,
		name           TEXT NOT NULL,
		edition_year   INTEGER NOT NULL DEFAULT 0,
		race_date      TEXT NOT NULL DEFAULT '',
		date_precision TEXT NOT NULL DEFAULT 'day',
		country        TEXT NOT NULL DEFAULT '',
		distance_m     INTEGER NOT NULL DEFAULT 0,
		status         TEXT NOT NULL DEFAULT 'later',
		entry_type     TEXT NOT NULL DEFAULT 'unknown',
		travel         TEXT NOT NULL DEFAULT '',
		url            TEXT NOT NULL DEFAULT '',
		series         TEXT NOT NULL DEFAULT '',
		texts          TEXT NOT NULL DEFAULT '{}',
		checked_at     TEXT NOT NULL DEFAULT '',
		created_at     TEXT NOT NULL DEFAULT '',
		updated_at     TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_race_events_date ON race_events(race_date);

	-- Dated milestones per race: entry/lottery windows, results, payment, price
	-- steps. due_time + tz are set when the organizer gives a clock time, so the
	-- UI and reminders can convert to the viewer's time zone.
	CREATE TABLE IF NOT EXISTS race_deadlines (
		id             INTEGER PRIMARY KEY,
		event_id       INTEGER NOT NULL REFERENCES race_events(id) ON DELETE CASCADE,
		kind           TEXT NOT NULL,
		due_date       TEXT NOT NULL,
		date_precision TEXT NOT NULL DEFAULT 'day',
		due_time       TEXT NOT NULL DEFAULT '',
		tz             TEXT NOT NULL DEFAULT '',
		expected       INTEGER NOT NULL DEFAULT 0,
		texts          TEXT NOT NULL DEFAULT '{}',
		created_at     TEXT NOT NULL DEFAULT '',
		updated_at     TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_race_deadlines_event ON race_deadlines(event_id);
	CREATE INDEX IF NOT EXISTS idx_race_deadlines_due ON race_deadlines(due_date);

	-- Change log for the catalog: one row per changed field, from manual edits
	-- or research runs. Drives the change history and change notifications.
	CREATE TABLE IF NOT EXISTS race_changes (
		id         INTEGER PRIMARY KEY,
		event_id   INTEGER NOT NULL REFERENCES race_events(id) ON DELETE CASCADE,
		field      TEXT NOT NULL,
		old_value  TEXT NOT NULL DEFAULT '',
		new_value  TEXT NOT NULL DEFAULT '',
		source     TEXT NOT NULL DEFAULT 'manual',
		user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_race_changes_event ON race_changes(event_id, created_at);

	-- A user's relationship to a catalog race (watching, in the lottery,
	-- registered...). notes are the user's own words, encrypted at rest.
	CREATE TABLE IF NOT EXISTS race_watch (
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		event_id       INTEGER NOT NULL REFERENCES race_events(id) ON DELETE CASCADE,
		state          TEXT NOT NULL DEFAULT 'watching',
		notes          TEXT NOT NULL DEFAULT '',
		stride_race_id INTEGER REFERENCES stride_races(id) ON DELETE SET NULL,
		created_at     TEXT NOT NULL DEFAULT '',
		updated_at     TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (user_id, event_id)
	);

	-- Deadline reminder pushes already sent (races.Notifier). due_key is the
	-- deadline's date/time when sent, so moving a deadline re-arms its reminders.
	CREATE TABLE IF NOT EXISTS race_reminders (
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		deadline_id INTEGER NOT NULL REFERENCES race_deadlines(id) ON DELETE CASCADE,
		slot        TEXT NOT NULL,
		due_key     TEXT NOT NULL,
		sent_at     TEXT NOT NULL,
		PRIMARY KEY (user_id, deadline_id, slot, due_key)
	);

	-- Google Calendar events Hytte created for a user's tracked races
	-- (races.SyncCalendar): item_key is "race:<event id>" or
	-- "deadline:<deadline id>"; synced_hash detects when an update is due.
	CREATE TABLE IF NOT EXISTS race_calendar_events (
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		item_key        TEXT NOT NULL,
		calendar_id     TEXT NOT NULL,
		google_event_id TEXT NOT NULL,
		synced_hash     TEXT NOT NULL,
		synced_at       TEXT NOT NULL,
		PRIMARY KEY (user_id, item_key)
	);

	-- Every status change of a user's race watch (races.SetWatch), so the
	-- lottery ledger can tell entered → got a place / not selected.
	CREATE TABLE IF NOT EXISTS race_watch_history (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		event_id   INTEGER NOT NULL REFERENCES race_events(id) ON DELETE CASCADE,
		from_state TEXT NOT NULL DEFAULT '',
		to_state   TEXT NOT NULL,
		at         TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_race_watch_history_user ON race_watch_history(user_id, event_id, at);

	-- Hall of fame (races.SaveResult): races a user — or a family member
	-- without an account (person_name) — has run. Imports wait as pending
	-- until confirmed. evidence and notes are encrypted (personal data).
	CREATE TABLE IF NOT EXISTS race_results (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		person_name    TEXT NOT NULL DEFAULT '',
		event_id       INTEGER REFERENCES race_events(id) ON DELETE SET NULL,
		race_name      TEXT NOT NULL,
		race_date      TEXT NOT NULL,
		date_exact     INTEGER NOT NULL DEFAULT 1,
		distance_m     INTEGER NOT NULL,
		city           TEXT NOT NULL DEFAULT '',
		country        TEXT NOT NULL DEFAULT '',
		finish_seconds INTEGER,
		time_source    TEXT NOT NULL DEFAULT '',
		time_url       TEXT NOT NULL DEFAULT '',
		bib            TEXT NOT NULL DEFAULT '',
		status         TEXT NOT NULL DEFAULT 'confirmed',
		confidence     TEXT NOT NULL DEFAULT '',
		source         TEXT NOT NULL DEFAULT 'manual',
		evidence       TEXT NOT NULL DEFAULT '',
		notes          TEXT NOT NULL DEFAULT '',
		created_at     TEXT NOT NULL,
		updated_at     TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_race_results_user ON race_results(user_id, race_date);

	-- Finished races that count toward series (World Marathon Majors,
	-- European Marathon Classics), keyed by race (london counts for both)
	-- and year, so finishes from before the catalog existed can be entered.
	CREATE TABLE IF NOT EXISTS race_series_finishes (
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		race_key       TEXT NOT NULL,
		year           INTEGER NOT NULL,
		finish_seconds INTEGER,
		source         TEXT NOT NULL DEFAULT 'manual',
		created_at     TEXT NOT NULL,
		PRIMARY KEY (user_id, race_key, year)
	);

	-- Trips (internal/trips): doc is the encrypted trip content (flights,
	-- stays, day plans, contacts, notes, all texts in nb/en/th). Members are
	-- the Hytte users among the travellers; they can edit like the owner.
	-- Family roster (trips phase A): everyone who travels. Hytte users get a
	-- row automatically (user_id set, name '' = their first name); others are
	-- added by an admin. name is encrypted.
	CREATE TABLE IF NOT EXISTS family_people (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER UNIQUE REFERENCES users(id) ON DELETE CASCADE,
		name       TEXT NOT NULL DEFAULT '',
		birth_year INTEGER,
		created_at TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT ''
	);

	-- Trip chat: one shared conversation per trip with Claude. content is
	-- encrypted; an assistant message is 'pending' while Claude answers.
	-- Deleted a month after the trip ends.
	CREATE TABLE IF NOT EXISTS trip_chat_messages (
		id         INTEGER PRIMARY KEY,
		trip_id    INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
		user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
		role       TEXT NOT NULL,
		content    TEXT NOT NULL DEFAULT '',
		status     TEXT NOT NULL DEFAULT 'done',
		changed    INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_trip_chat_trip ON trip_chat_messages(trip_id, id);

	-- Pictures sent in a trip chat: data is the encrypted picture, description
	-- what a vision pass read from it (encrypted). Gone with their message.
	CREATE TABLE IF NOT EXISTS trip_chat_images (
		id          INTEGER PRIMARY KEY,
		trip_id     INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
		message_id  INTEGER NOT NULL REFERENCES trip_chat_messages(id) ON DELETE CASCADE,
		mime        TEXT NOT NULL,
		data        TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_trip_chat_images ON trip_chat_images(trip_id, message_id);

	-- What the trip assistant remembers about the family across trips
	-- (encrypted short notes it writes itself).
	CREATE TABLE IF NOT EXISTS trip_assistant_notes (
		id         INTEGER PRIMARY KEY,
		note       TEXT NOT NULL,
		created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at TEXT NOT NULL
	);

	-- Trip price searches (Google Flights / Hotels via SerpApi): one row per
	-- search, kept as price history. options holds the top offers as JSON.
	CREATE TABLE IF NOT EXISTS trip_price_quotes (
		id           INTEGER PRIMARY KEY,
		trip_id      INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
		kind         TEXT NOT NULL,
		start_date   TEXT NOT NULL,
		end_date     TEXT NOT NULL,
		params_hash  TEXT NOT NULL DEFAULT '',
		status       TEXT NOT NULL DEFAULT 'pending',
		searched_at  TEXT NOT NULL,
		cheapest     REAL,
		currency     TEXT NOT NULL DEFAULT 'NOK',
		price_level  TEXT NOT NULL DEFAULT '',
		typical_low  REAL,
		typical_high REAL,
		options      TEXT NOT NULL DEFAULT '[]',
		link         TEXT NOT NULL DEFAULT '',
		error        TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_trip_price_quotes ON trip_price_quotes(trip_id, kind, start_date, end_date, id);
	CREATE INDEX IF NOT EXISTS idx_trip_price_quotes_month ON trip_price_quotes(searched_at);

	CREATE TABLE IF NOT EXISTS trips (
		id            INTEGER PRIMARY KEY,
		owner_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		kind          TEXT NOT NULL,
		start_date    TEXT NOT NULL,
		end_date      TEXT NOT NULL,
		home_tz       TEXT NOT NULL,
		dest_tz       TEXT NOT NULL,
		share_family  INTEGER NOT NULL DEFAULT 0,
		race_event_id INTEGER REFERENCES race_events(id) ON DELETE SET NULL,
		result_id     INTEGER REFERENCES race_results(id) ON DELETE SET NULL,
		doc           TEXT NOT NULL,
		created_at    TEXT NOT NULL,
		updated_at    TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_trips_owner ON trips(owner_id, start_date);

	CREATE TABLE IF NOT EXISTS trip_members (
		trip_id INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		PRIMARY KEY (trip_id, user_id)
	);

	-- Checklists are rows so several travellers can tick at once; texts are
	-- encrypted JSON in nb/en/th, done_by records who ticked.
	CREATE TABLE IF NOT EXISTS trip_check_groups (
		id       INTEGER PRIMARY KEY,
		trip_id  INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
		phase    TEXT NOT NULL DEFAULT '',
		title    TEXT NOT NULL,
		position INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS trip_check_items (
		id           INTEGER PRIMARY KEY,
		group_id     INTEGER NOT NULL REFERENCES trip_check_groups(id) ON DELETE CASCADE,
		trip_id      INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
		texts        TEXT NOT NULL,
		urgent       INTEGER NOT NULL DEFAULT 0,
		done         INTEGER NOT NULL DEFAULT 0,
		done_by      INTEGER REFERENCES users(id) ON DELETE SET NULL,
		done_by_name TEXT NOT NULL DEFAULT '',
		done_at      TEXT NOT NULL DEFAULT '',
		position     INTEGER NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_trip_check_items_trip ON trip_check_items(trip_id);

	-- App-wide settings for the race catalog (research limits). Shared, so
	-- not per-user preferences.
	CREATE TABLE IF NOT EXISTS race_settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT '',
		updated_by INTEGER REFERENCES users(id) ON DELETE SET NULL
	);

	-- Automatic research (races.Researcher): one row per Claude call that
	-- checked a race (kind 'race', event_id set) or looked for missing races
	-- (kind 'discover'). Drives the research log, the daily cost cap and the
	-- "last checked automatically" line on a race.
	CREATE TABLE IF NOT EXISTS race_research_runs (
		id          INTEGER PRIMARY KEY,
		kind        TEXT NOT NULL,
		event_id    INTEGER REFERENCES race_events(id) ON DELETE CASCADE,
		trigger     TEXT NOT NULL,
		user_id     INTEGER REFERENCES users(id) ON DELETE SET NULL,
		status      TEXT NOT NULL,
		started_at  TEXT NOT NULL,
		finished_at TEXT NOT NULL DEFAULT '',
		cost_usd    REAL NOT NULL DEFAULT 0,
		changes     INTEGER NOT NULL DEFAULT 0,
		summary     TEXT NOT NULL DEFAULT '',
		sources     TEXT NOT NULL DEFAULT '[]',
		error       TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_race_research_runs_event ON race_research_runs(event_id, started_at);
	CREATE INDEX IF NOT EXISTS idx_race_research_runs_started ON race_research_runs(started_at);

	-- Catalog changes already pushed to a watcher, so each change is announced
	-- to each user once (a quiet-hours hold just delays it to a later pass).
	CREATE TABLE IF NOT EXISTS race_change_deliveries (
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		change_id    INTEGER NOT NULL REFERENCES race_changes(id) ON DELETE CASCADE,
		delivered_at TEXT NOT NULL,
		PRIMARY KEY (user_id, change_id)
	);

	-- Cache of LLM relevance scores. profile_version is bumped whenever the
	-- user's feedback set changes, invalidating stale scores.
	CREATE TABLE IF NOT EXISTS news_scores (
		user_id         INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		article_id      TEXT NOT NULL,
		score           INTEGER NOT NULL DEFAULT 0,
		reason          TEXT NOT NULL DEFAULT '',
		profile_version INTEGER NOT NULL DEFAULT 0,
		created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (user_id, article_id)
	);

	-- Recipes (Hytte-evi4c). Free-form text — recipe title and notes, the
	-- ingredient line, the step instruction — is encrypted at rest. Tags,
	-- ratings, timestamps, ingredient quantity/unit/name and step duration stay
	-- plaintext because the store filters, sorts and scales on them.
	CREATE TABLE IF NOT EXISTS recipes (
		id             INTEGER PRIMARY KEY,
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		title          TEXT NOT NULL DEFAULT '',  -- encrypted
		notes          TEXT NOT NULL DEFAULT '',  -- encrypted
		servings       INTEGER NOT NULL DEFAULT 0,
		rating         INTEGER,
		rated_at       TEXT,
		last_cooked_at TEXT,
		created_at     TEXT NOT NULL DEFAULT '',
		updated_at     TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_recipes_user ON recipes(user_id);

	CREATE TABLE IF NOT EXISTS recipe_ingredients (
		id        INTEGER PRIMARY KEY,
		recipe_id INTEGER NOT NULL REFERENCES recipes(id) ON DELETE CASCADE,
		position  INTEGER NOT NULL DEFAULT 0,
		text      TEXT NOT NULL DEFAULT '',  -- encrypted
		quantity  REAL NOT NULL DEFAULT 0,
		unit      TEXT NOT NULL DEFAULT '',
		name      TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_recipe_ingredients_recipe ON recipe_ingredients(recipe_id, position);

	CREATE TABLE IF NOT EXISTS recipe_steps (
		id               INTEGER PRIMARY KEY,
		recipe_id        INTEGER NOT NULL REFERENCES recipes(id) ON DELETE CASCADE,
		position         INTEGER NOT NULL DEFAULT 0,
		text             TEXT NOT NULL DEFAULT '',  -- encrypted
		duration_seconds INTEGER NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_recipe_steps_recipe ON recipe_steps(recipe_id, position);

	CREATE TABLE IF NOT EXISTS recipe_tags (
		recipe_id INTEGER NOT NULL REFERENCES recipes(id) ON DELETE CASCADE,
		tag       TEXT NOT NULL,
		PRIMARY KEY (recipe_id, tag)
	);

	CREATE INDEX IF NOT EXISTS idx_recipe_tags_tag ON recipe_tags(tag);

	CREATE TABLE IF NOT EXISTS recipe_cooks (
		id        INTEGER PRIMARY KEY,
		recipe_id INTEGER NOT NULL REFERENCES recipes(id) ON DELETE CASCADE,
		user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		cooked_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_recipe_cooks_recipe ON recipe_cooks(recipe_id, cooked_at);

	CREATE TABLE IF NOT EXISTS meal_plan_entries (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		recipe_id  INTEGER NOT NULL REFERENCES recipes(id) ON DELETE CASCADE,
		plan_date  TEXT NOT NULL DEFAULT '',
		slot       TEXT NOT NULL DEFAULT 'dinner' CHECK (slot IN ('breakfast', 'lunch', 'dinner', 'snack')),
		created_at TEXT NOT NULL DEFAULT ''
	);

	-- One entry per user, day and slot: PUT /api/recipes/plan upserts on this
	-- conflict target so repeated writes of the same slot stay idempotent. The
	-- index also covers the (user_id, plan_date) week lookups, so the earlier
	-- non-unique index on that prefix is redundant and gets dropped.
	DROP INDEX IF EXISTS idx_meal_plan_entries_user_date;
	CREATE UNIQUE INDEX IF NOT EXISTS idx_meal_plan_entries_user_date_slot ON meal_plan_entries(user_id, plan_date, slot);

	-- Livestream sessions (Hytte-krwxy). One row per "Go live" from the phone
	-- broadcaster page. stream_key names the MediaMTX path live/<stream_key> and
	-- never leaves the server (the frontend only sees the numeric id; Hytte
	-- proxies WHIP/WHEP/HLS). title is encrypted; status and timestamps stay
	-- plaintext because the live list and the stale-session reaper filter on them.
	CREATE TABLE IF NOT EXISTS live_sessions (
		id           INTEGER PRIMARY KEY,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		stream_key   TEXT NOT NULL UNIQUE,
		title        TEXT NOT NULL DEFAULT '',  -- encrypted
		status       TEXT NOT NULL DEFAULT 'live' CHECK (status IN ('live', 'ended')),
		started_at   TEXT NOT NULL DEFAULT '',
		ended_at     TEXT NOT NULL DEFAULT '',
		last_seen_at TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_live_sessions_status ON live_sessions(status);
	CREATE INDEX IF NOT EXISTS idx_live_sessions_user ON live_sessions(user_id);

	-- Replay of a broadcast the owner chose to record. MediaMTX writes fMP4
	-- segments while live; when the session ends Hytte remuxes them into one
	-- MP4 (file_name, under LIVE_RECORDINGS_DIR). workout_id is filled in once
	-- a workout that overlaps the broadcast has been synced.
	CREATE TABLE IF NOT EXISTS live_recordings (
		id               INTEGER PRIMARY KEY,
		session_id       INTEGER NOT NULL UNIQUE REFERENCES live_sessions(id) ON DELETE CASCADE,
		user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		status           TEXT NOT NULL DEFAULT 'recording' CHECK (status IN ('recording', 'processing', 'ready', 'failed')),
		file_name        TEXT NOT NULL DEFAULT '',
		size_bytes       INTEGER NOT NULL DEFAULT 0,
		duration_seconds REAL NOT NULL DEFAULT 0,
		workout_id       INTEGER REFERENCES workouts(id) ON DELETE SET NULL,
		error            TEXT NOT NULL DEFAULT '',
		created_at       TEXT NOT NULL DEFAULT '',
		updated_at       TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_live_recordings_user ON live_recordings(user_id);

	-- GPS track shared while live (opt-in per broadcast). Each point's
	-- {lat,lon,alt,acc} JSON is encrypted; recorded_at stays plaintext for
	-- ordering and incremental polling. Purged when the session ends unless
	-- the broadcast was recorded (the replay shows the route).
	CREATE TABLE IF NOT EXISTS live_track_points (
		id          INTEGER PRIMARY KEY,
		session_id  INTEGER NOT NULL REFERENCES live_sessions(id) ON DELETE CASCADE,
		recorded_at TEXT NOT NULL DEFAULT '',
		point       TEXT NOT NULL DEFAULT ''  -- encrypted
	);

	CREATE INDEX IF NOT EXISTS idx_live_track_points_session ON live_track_points(session_id, id);

	-- Personal "My live link" per user: a permanent share link that always
	-- shows whatever the user is streaming right now. token_hash (SHA-256) is
	-- the lookup key; token is kept encrypted so the owner can copy it again.
	CREATE TABLE IF NOT EXISTS live_user_links (
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		token_hash TEXT NOT NULL UNIQUE,
		token      TEXT NOT NULL DEFAULT '',  -- encrypted
		created_at TEXT NOT NULL DEFAULT ''
	);

	`

	_, err := db.Exec(schema)
	if err != nil {
		return err
	}

	// Clean up orphaned workout child rows left behind by deletes that
	// occurred before ON DELETE CASCADE was properly enforced (Hytte-c93).
	// These statements are no-ops on databases without orphans.
	orphanCleanup := `
	DELETE FROM workout_laps WHERE workout_id NOT IN (SELECT id FROM workouts);
	DELETE FROM workout_samples WHERE workout_id NOT IN (SELECT id FROM workouts);
	DELETE FROM workout_tags WHERE workout_id NOT IN (SELECT id FROM workouts);`

	_, err = db.Exec(orphanCleanup)
	if err != nil {
		return err
	}

	// The goal_race_* preferences were removed with the Stride macro plan
	// (Hytte-ifjr2.10): races live in stride_races now, the settings UI for
	// them is gone and the preferences allow-list drops new writes. Without
	// this, rows written before the removal would linger forever — still
	// echoed by GET /api/settings/preferences and the data export — with no
	// way for the user to delete them.
	//
	// This is a one-time cleanup, not a standing rule: a schema_migrations
	// sentinel keeps the DELETE from re-running on every process start, so a
	// future feature that legitimately reintroduces a goal_race_* key is not
	// silently wiped at the next restart.
	var goalRaceCleaned int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE key = 'goal_race_prefs_removed'`).Scan(&goalRaceCleaned); err != nil {
		return fmt.Errorf("check goal_race preferences migration: %w", err)
	}
	if goalRaceCleaned == 0 {
		if _, err := db.Exec(`DELETE FROM user_preferences WHERE key LIKE 'goal_race_%'`); err != nil {
			return fmt.Errorf("remove legacy goal_race preferences: %w", err)
		}
		if _, err := db.Exec(`INSERT OR IGNORE INTO schema_migrations (key, value) VALUES ('goal_race_prefs_removed', '1')`); err != nil {
			return fmt.Errorf("record goal_race preferences migration: %w", err)
		}
	}

	// Migrate training_insights to composite PRIMARY KEY (workout_id, user_id) — Hytte-5co review.
	// The original schema used workout_id as the sole PK; SQLite requires a full table
	// recreation to change the primary key.  We detect the old schema by counting
	// PK columns: old = 1 (workout_id only), new = 2 (workout_id + user_id).
	var insightsPKCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('training_insights') WHERE pk > 0`).Scan(&insightsPKCount); err != nil {
		return fmt.Errorf("check training_insights pk: %w", err)
	}
	if insightsPKCount == 1 {
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin training_insights migration: %w", err)
		}
		migrationSteps := []string{
			`CREATE TABLE training_insights_v2 (
				workout_id INTEGER NOT NULL REFERENCES workouts(id) ON DELETE CASCADE,
				user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				response   TEXT NOT NULL DEFAULT '{}',
				model      TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (workout_id, user_id)
			)`,
			`INSERT OR IGNORE INTO training_insights_v2
				SELECT workout_id, user_id, response, model, created_at FROM training_insights`,
			`DROP TABLE training_insights`,
			`ALTER TABLE training_insights_v2 RENAME TO training_insights`,
			`CREATE INDEX IF NOT EXISTS idx_training_insights_user_id ON training_insights(user_id)`,
		}
		for _, step := range migrationSteps {
			if _, err := tx.Exec(step); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate training_insights pk: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit training_insights migration: %w", err)
		}
	}

	// Add is_admin column to users table (Hytte-2lp). ALTER TABLE is a
	// no-op if the column already exists, but SQLite does not support
	// IF NOT EXISTS for columns, so we check the schema first.
	var hasAdmin int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'is_admin'`).Scan(&hasAdmin); err != nil {
		return fmt.Errorf("check is_admin column: %w", err)
	}
	if hasAdmin == 0 {
		if _, err := db.Exec(`ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
		// Promote the earliest registered user to admin (if any exist).
		// On a fresh DB this is a no-op; UpsertUser handles first-user promotion.
		if _, err := db.Exec(`UPDATE users SET is_admin = 1 WHERE id = (SELECT MIN(id) FROM users)`); err != nil {
			return err
		}
	}

	// Add title_source column to workouts table (Hytte-h7v).
	var hasTitleSource int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'title_source'`).Scan(&hasTitleSource); err != nil {
		return fmt.Errorf("check title_source column: %w", err)
	}
	if hasTitleSource == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN title_source TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}

	// Add title column to workout_analyses table (Hytte-h7v).
	var hasAnalysisTitle int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workout_analyses') WHERE name = 'title'`).Scan(&hasAnalysisTitle); err != nil {
		return fmt.Errorf("check workout_analyses title column: %w", err)
	}
	if hasAnalysisTitle == 0 {
		if _, err := db.Exec(`ALTER TABLE workout_analyses ADD COLUMN title TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}

	// Add confidence_score and confidence_note columns to workout_analyses table (Hytte-z952).
	var hasAnalysisConfidenceScore int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workout_analyses') WHERE name = 'confidence_score'`).Scan(&hasAnalysisConfidenceScore); err != nil {
		return fmt.Errorf("check workout_analyses confidence_score column: %w", err)
	}
	if hasAnalysisConfidenceScore == 0 {
		if _, err := db.Exec(`ALTER TABLE workout_analyses ADD COLUMN confidence_score REAL NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	var hasAnalysisConfidenceNote int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workout_analyses') WHERE name = 'confidence_note'`).Scan(&hasAnalysisConfidenceNote); err != nil {
		return fmt.Errorf("check workout_analyses confidence_note column: %w", err)
	}
	if hasAnalysisConfidenceNote == 0 {
		if _, err := db.Exec(`ALTER TABLE workout_analyses ADD COLUMN confidence_note TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}

	// Add sub_sport and is_indoor columns to workouts table (Hytte-73t).
	// Check each column independently so a partially-migrated DB gets fully upgraded.
	var hasSubSport int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'sub_sport'`).Scan(&hasSubSport); err != nil {
		return fmt.Errorf("check sub_sport column: %w", err)
	}
	if hasSubSport == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN sub_sport TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	var hasIsIndoor int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'is_indoor'`).Scan(&hasIsIndoor); err != nil {
		return fmt.Errorf("check is_indoor column: %w", err)
	}
	if hasIsIndoor == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN is_indoor INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}

	// Add analysis_status column to workouts table (Hytte-9ik).
	var hasAnalysisStatus int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'analysis_status'`).Scan(&hasAnalysisStatus); err != nil {
		return fmt.Errorf("check analysis_status column: %w", err)
	}
	if hasAnalysisStatus == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN analysis_status TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}

	// Add workout_id column to lactate_tests table (Hytte-f8av).
	var hasWorkoutID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('lactate_tests') WHERE name = 'workout_id'`).Scan(&hasWorkoutID); err != nil {
		return fmt.Errorf("check workout_id column: %w", err)
	}
	if hasWorkoutID == 0 {
		if _, err := db.Exec(`ALTER TABLE lactate_tests ADD COLUMN workout_id INTEGER REFERENCES workouts(id) ON DELETE SET NULL`); err != nil {
			return err
		}
	}

	// Add training_load, hr_drift_pct, pace_cv_pct columns to workouts table (Hytte-53c7).
	var hasTrainingLoad int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'training_load'`).Scan(&hasTrainingLoad); err != nil {
		return fmt.Errorf("check training_load column: %w", err)
	}
	if hasTrainingLoad == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN training_load REAL`); err != nil {
			return err
		}
	}
	var hasHRDriftPct int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'hr_drift_pct'`).Scan(&hasHRDriftPct); err != nil {
		return fmt.Errorf("check hr_drift_pct column: %w", err)
	}
	if hasHRDriftPct == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN hr_drift_pct REAL`); err != nil {
			return err
		}
	}
	var hasPaceCVPct int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'pace_cv_pct'`).Scan(&hasPaceCVPct); err != nil {
		return fmt.Errorf("check pace_cv_pct column: %w", err)
	}
	if hasPaceCVPct == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN pace_cv_pct REAL`); err != nil {
			return err
		}
	}

	// Migrate training_summaries to composite PK (user_id, period, week_start) and add AI fields — Hytte-g1w9.
	// Old schema: PK (user_id, week_start). New schema: PK (user_id, period, week_start) + prompt/response_json/model.
	var tsSummaryPKCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('training_summaries') WHERE pk > 0`).Scan(&tsSummaryPKCount); err != nil {
		return fmt.Errorf("check training_summaries pk: %w", err)
	}
	if tsSummaryPKCount != 3 {
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin training_summaries migration: %w", err)
		}
		tsMigrationSteps := []string{
			`CREATE TABLE training_summaries_v2 (
				user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				period        TEXT NOT NULL DEFAULT 'week',
				week_start    TEXT NOT NULL,
				status        TEXT NOT NULL DEFAULT '',
				acr           REAL,
				acute_load    REAL NOT NULL DEFAULT 0,
				chronic_load  REAL NOT NULL DEFAULT 0,
				prompt        TEXT NOT NULL DEFAULT '',
				response_json TEXT NOT NULL DEFAULT '',
				model         TEXT NOT NULL DEFAULT '',
				updated_at    TEXT NOT NULL DEFAULT '',
				PRIMARY KEY (user_id, period, week_start)
			)`,
			`INSERT OR IGNORE INTO training_summaries_v2
				(user_id, period, week_start, status, acr, acute_load, chronic_load, updated_at)
				SELECT user_id, 'week', week_start, status, acr, acute_load, chronic_load, updated_at
				FROM training_summaries`,
			`DROP TABLE training_summaries`,
			`ALTER TABLE training_summaries_v2 RENAME TO training_summaries`,
		}
		for _, step := range tsMigrationSteps {
			if _, err := tx.Exec(step); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate training_summaries: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit training_summaries migration: %w", err)
		}
	}

	// Migrate existing session tokens to SHA-256 hashes.
	// Raw tokens are 64-char hex (32 bytes); SHA-256 hex hashes are also 64-char
	// but have different character distribution. We detect unhashed tokens by
	// checking if any token, when hashed, differs from itself (they all will
	// unless already hashed). A simpler signal: run once and mark done with a
	// pragma or sentinel. We use a safe approach: hash all tokens that aren't
	// already hashed. Since we can't distinguish raw from hash by format alone,
	// we use a migration flag in a dedicated table.
	var migrated int
	db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name = 'token'`).Scan(&migrated)
	if migrated > 0 {
		// Check if migration was already done by looking for a sentinel row in
		// schema_migrations (no FK constraints, unlike user_preferences).
		var done int
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE key = 'session_hash_migrated'`).Scan(&done); err != nil {
			return fmt.Errorf("check session hash sentinel: %w", err)
		}
		if done == 0 {
			// Hash all existing raw tokens inside a transaction so the sentinel
			// is only written after all updates succeed. Any error rolls back
			// the entire migration, leaving the DB in a consistent state.
			tx, err := db.Begin()
			if err != nil {
				return fmt.Errorf("begin session hash migration tx: %w", err)
			}
			rows, err := tx.Query(`SELECT rowid, token FROM sessions`)
			if err != nil {
				tx.Rollback()
				return fmt.Errorf("query sessions for hash migration: %w", err)
			}
			type row struct {
				rowid int64
				token string
			}
			var toUpdate []row
			for rows.Next() {
				var r row
				if err := rows.Scan(&r.rowid, &r.token); err != nil {
					rows.Close()
					tx.Rollback()
					return fmt.Errorf("scan session row: %w", err)
				}
				toUpdate = append(toUpdate, r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				tx.Rollback()
				return fmt.Errorf("iterate sessions for hash migration: %w", err)
			}
			for _, r := range toUpdate {
				h := hashSessionToken(r.token)
				if _, err := tx.Exec(`UPDATE sessions SET token = ? WHERE rowid = ?`, h, r.rowid); err != nil {
					tx.Rollback()
					return fmt.Errorf("update session token hash: %w", err)
				}
			}
			if _, err := tx.Exec(`INSERT OR IGNORE INTO schema_migrations (key, value) VALUES ('session_hash_migrated', '1')`); err != nil {
				tx.Rollback()
				return fmt.Errorf("set session hash sentinel: %w", err)
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit session hash migration: %w", err)
			}
		}
	}

	// Encrypt existing plaintext sensitive data in-place (Hytte-5nuh).
	// This mirrors the storage layer encryption (Hytte-to51) which encrypts
	// new data on write; this migration handles pre-existing rows.
	if err := migrateEncryptData(db); err != nil {
		return fmt.Errorf("encrypt data migration: %w", err)
	}

	// Add tier column to badge_definitions (Hytte-0sgn).
	var hasBadgeTier int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('badge_definitions') WHERE name = 'tier'`).Scan(&hasBadgeTier); err != nil {
		return fmt.Errorf("check badge_definitions tier column: %w", err)
	}
	if hasBadgeTier == 0 {
		if _, err := db.Exec(`ALTER TABLE badge_definitions ADD COLUMN tier TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add badge_definitions tier column: %w", err)
		}
	}

	// Add completed_at column to challenge_participants (Hytte-rrpq).
	// Empty string means the participant has not yet completed the challenge.
	var hasCompletedAt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('challenge_participants') WHERE name = 'completed_at'`).Scan(&hasCompletedAt); err != nil {
		return fmt.Errorf("check challenge_participants completed_at column: %w", err)
	}
	if hasCompletedAt == 0 {
		if _, err := db.Exec(`ALTER TABLE challenge_participants ADD COLUMN completed_at TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add challenge_participants completed_at column: %w", err)
		}
	}

	// Add is_system column to family_challenges for system-generated weekly challenges (Hytte-cpn4).
	var hasIsSystem int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('family_challenges') WHERE name = 'is_system'`).Scan(&hasIsSystem); err != nil {
		return fmt.Errorf("check family_challenges is_system column: %w", err)
	}
	if hasIsSystem == 0 {
		if _, err := db.Exec(`ALTER TABLE family_challenges ADD COLUMN is_system INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add family_challenges is_system column: %w", err)
		}
	}

	// Ensure the system user (id=0) exists. It acts as the creator for system-generated
	// weekly challenges (Hytte-cpn4). The system user is never a real login account.
	if _, err := db.Exec(`
		INSERT OR IGNORE INTO users (id, email, name, picture, google_id)
		VALUES (0, 'system@hytte.internal', 'System', '', 'system')
	`); err != nil {
		return fmt.Errorf("insert system user: %w", err)
	}

	// Add quality_bonus column to allowance_completions (Hytte-nuqd).
	var hasQualityBonus int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('allowance_completions') WHERE name = 'quality_bonus'`).Scan(&hasQualityBonus); err != nil {
		return fmt.Errorf("check quality_bonus column: %w", err)
	}
	if hasQualityBonus == 0 {
		if _, err := db.Exec(`ALTER TABLE allowance_completions ADD COLUMN quality_bonus REAL NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add allowance_completions quality_bonus column: %w", err)
		}
	}

	// Add team chore columns to allowance_chores (Hytte-jzbr).
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"completion_mode", `ALTER TABLE allowance_chores ADD COLUMN completion_mode TEXT NOT NULL DEFAULT 'solo'`},
		{"min_team_size", `ALTER TABLE allowance_chores ADD COLUMN min_team_size INTEGER NOT NULL DEFAULT 2`},
		{"team_bonus_pct", `ALTER TABLE allowance_chores ADD COLUMN team_bonus_pct REAL NOT NULL DEFAULT 10.0`},
	} {
		var has int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('allowance_chores') WHERE name = ?`, col.name).Scan(&has); err != nil {
			return fmt.Errorf("check allowance_chores.%s column: %w", col.name, err)
		}
		if has == 0 {
			if _, err := db.Exec(col.ddl); err != nil {
				return fmt.Errorf("add allowance_chores.%s column: %w", col.name, err)
			}
		}
	}

	// Add photo_path column to allowance_completions (Hytte-jedh).
	var hasPhotoPath int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('allowance_completions') WHERE name = 'photo_path'`).Scan(&hasPhotoPath); err != nil {
		return fmt.Errorf("check allowance_completions photo_path column: %w", err)
	}
	if hasPhotoPath == 0 {
		if _, err := db.Exec(`ALTER TABLE allowance_completions ADD COLUMN photo_path TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add allowance_completions photo_path column: %w", err)
		}
	}

	// Add rejection_reason column to allowance_completions (Hytte-hd4iq).
	// Kept apart from notes so a kid's own note is never shown as the parent's reason.
	var hasRejectionReason int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('allowance_completions') WHERE name = 'rejection_reason'`).Scan(&hasRejectionReason); err != nil {
		return fmt.Errorf("check allowance_completions rejection_reason column: %w", err)
	}
	if hasRejectionReason == 0 {
		if _, err := db.Exec(`ALTER TABLE allowance_completions ADD COLUMN rejection_reason TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add allowance_completions rejection_reason column: %w", err)
		}
	}

	// Add unapproved_at column to allowance_completions (Hytte-8w9nt).
	// Restarts the auto-approve window when a parent un-approves a completion.
	var hasUnapprovedAt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('allowance_completions') WHERE name = 'unapproved_at'`).Scan(&hasUnapprovedAt); err != nil {
		return fmt.Errorf("check allowance_completions unapproved_at column: %w", err)
	}
	if hasUnapprovedAt == 0 {
		if _, err := db.Exec(`ALTER TABLE allowance_completions ADD COLUMN unapproved_at TEXT`); err != nil {
			return fmt.Errorf("add allowance_completions unapproved_at column: %w", err)
		}
	}

	// Add description column to budget_recurring (Hytte-mro9).
	var hasRecurringDesc int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_recurring') WHERE name = 'description'`).Scan(&hasRecurringDesc); err != nil {
		return fmt.Errorf("check budget_recurring description column: %w", err)
	}
	if hasRecurringDesc == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_recurring ADD COLUMN description TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add budget_recurring description column: %w", err)
		}
	}

	// Add active column to budget_recurring (Hytte-mro9).
	var hasRecurringActive int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_recurring') WHERE name = 'active'`).Scan(&hasRecurringActive); err != nil {
		return fmt.Errorf("check budget_recurring active column: %w", err)
	}
	if hasRecurringActive == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_recurring ADD COLUMN active INTEGER NOT NULL DEFAULT 1`); err != nil {
			return fmt.Errorf("add budget_recurring active column: %w", err)
		}
	}

	// Add credit_limit column to budget_accounts (Hytte-9li5).
	var hasCreditLimit int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_accounts') WHERE name = 'credit_limit'`).Scan(&hasCreditLimit); err != nil {
		return fmt.Errorf("check budget_accounts credit_limit column: %w", err)
	}
	if hasCreditLimit == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_accounts ADD COLUMN credit_limit REAL NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add budget_accounts credit_limit column: %w", err)
		}
	}

	// Seed default AI prompt templates (Hytte-434x).
	if err := seedDefaultAIPrompts(db); err != nil {
		return fmt.Errorf("seed ai prompts: %w", err)
	}

	// Add budget_transaction_id to salary_records (Hytte-65qy).
	// Tracks the budget transaction created by the salary-to-budget sync endpoint.
	var hasBudgetTxID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('salary_records') WHERE name = 'budget_transaction_id'`).Scan(&hasBudgetTxID); err != nil {
		return fmt.Errorf("check salary_records budget_transaction_id column: %w", err)
	}
	if hasBudgetTxID == 0 {
		if _, err := db.Exec(`ALTER TABLE salary_records ADD COLUMN budget_transaction_id INTEGER`); err != nil {
			return fmt.Errorf("add salary_records budget_transaction_id column: %w", err)
		}
	}

	// Add first_payment_date column to budget_loans.
	var hasFirstPaymentDate int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_loans') WHERE name = 'first_payment_date'`).Scan(&hasFirstPaymentDate); err != nil {
		return fmt.Errorf("check budget_loans first_payment_date column: %w", err)
	}
	if hasFirstPaymentDate == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_loans ADD COLUMN first_payment_date TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add budget_loans first_payment_date column: %w", err)
		}
	}

	// Add payment_day column to budget_loans.
	var hasPaymentDay int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_loans') WHERE name = 'payment_day'`).Scan(&hasPaymentDay); err != nil {
		return fmt.Errorf("check budget_loans payment_day column: %w", err)
	}
	if hasPaymentDay == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_loans ADD COLUMN payment_day INTEGER NOT NULL DEFAULT 1`); err != nil {
			return fmt.Errorf("add budget_loans payment_day column: %w", err)
		}
	}

	// Add split_type and split_pct columns to budget_recurring (Hytte-lyiw).
	var hasRecurringSplitType int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_recurring') WHERE name = 'split_type'`).Scan(&hasRecurringSplitType); err != nil {
		return fmt.Errorf("check budget_recurring split_type column: %w", err)
	}
	if hasRecurringSplitType == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_recurring ADD COLUMN split_type TEXT NOT NULL DEFAULT 'percentage'`); err != nil {
			return fmt.Errorf("add budget_recurring split_type column: %w", err)
		}
	}
	var hasRecurringSplitPct int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_recurring') WHERE name = 'split_pct'`).Scan(&hasRecurringSplitPct); err != nil {
		return fmt.Errorf("check budget_recurring split_pct column: %w", err)
	}
	if hasRecurringSplitPct == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_recurring ADD COLUMN split_pct REAL`); err != nil {
			return fmt.Errorf("add budget_recurring split_pct column: %w", err)
		}
	}

	// Add variable_id FK to budget_recurring (Hytte-2p2f): when set, the recurring rule's
	// amount is driven by that month's variable bill entries instead of the fixed amount field.
	var hasRecurringVariableID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_recurring') WHERE name = 'variable_id'`).Scan(&hasRecurringVariableID); err != nil {
		return fmt.Errorf("check budget_recurring variable_id column: %w", err)
	}
	if hasRecurringVariableID == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_recurring ADD COLUMN variable_id INTEGER REFERENCES budget_variable_bills(id) ON DELETE SET NULL`); err != nil {
			return fmt.Errorf("add budget_recurring variable_id column: %w", err)
		}
	}

	// Add credit_card_id to budget_variable_bills (Hytte-db4p): links a variable bill to a
	// credit card so that imported transactions automatically update the bill total.
	var hasVariableBillsCreditCardID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('budget_variable_bills') WHERE name = 'credit_card_id'`).Scan(&hasVariableBillsCreditCardID); err != nil {
		return fmt.Errorf("check budget_variable_bills credit_card_id column: %w", err)
	}
	if hasVariableBillsCreditCardID == 0 {
		if _, err := db.Exec(`ALTER TABLE budget_variable_bills ADD COLUMN credit_card_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add budget_variable_bills credit_card_id column: %w", err)
		}
	}
	// Add deferred_to_next_month to credit_card_transactions (Hytte-fxlo): allows marking
	// a settled transaction as deferred so it is excluded from the current billing period
	// and counted in the next period instead.
	var hasDeferredCol int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('credit_card_transactions') WHERE name = 'deferred_to_next_month'`).Scan(&hasDeferredCol); err != nil {
		return fmt.Errorf("check credit_card_transactions deferred_to_next_month column: %w", err)
	}
	if hasDeferredCol == 0 {
		if _, err := db.Exec(`ALTER TABLE credit_card_transactions ADD COLUMN deferred_to_next_month INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add credit_card_transactions deferred_to_next_month column: %w", err)
		}
	}

	// Create credit_card_id indexes (must be after migration adds the column).
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_budget_variable_bills_user_credit_card_id ON budget_variable_bills(user_id, credit_card_id)`); err != nil {
		return fmt.Errorf("create credit_card_id index: %w", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_budget_variable_bills_user_credit_card_id_unique
		ON budget_variable_bills(user_id, credit_card_id)
		WHERE credit_card_id <> ''`); err != nil {
		return fmt.Errorf("create credit_card_id unique index: %w", err)
	}

	// Add is_internal to work_sessions (Hytte-0rlp): marks a session as internal
	// company time (meetings, admin) that is billable at the internal hourly rate.
	var hasWorkSessionsIsInternal int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('work_sessions') WHERE name = 'is_internal'`).Scan(&hasWorkSessionsIsInternal); err != nil {
		return fmt.Errorf("check work_sessions is_internal column: %w", err)
	}
	if hasWorkSessionsIsInternal == 0 {
		if _, err := db.Exec(`ALTER TABLE work_sessions ADD COLUMN is_internal INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add work_sessions is_internal column: %w", err)
		}
	}

	// Add crosses_midnight to work_sessions (Hytte-13jsf): marks a session whose
	// end_time falls on the day after start_time (e.g. 22:00 → 02:00). The whole
	// session is still attributed to the start date; the duration adds 24h.
	var hasWorkSessionsCrossesMidnight int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('work_sessions') WHERE name = 'crosses_midnight'`).Scan(&hasWorkSessionsCrossesMidnight); err != nil {
		return fmt.Errorf("check work_sessions crosses_midnight column: %w", err)
	}
	if hasWorkSessionsCrossesMidnight == 0 {
		if _, err := db.Exec(`ALTER TABLE work_sessions ADD COLUMN crosses_midnight INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add work_sessions crosses_midnight column: %w", err)
		}
	}

	// Add to_flex to work_sessions: a session whose whole duration goes straight
	// to the flex pool instead of being reported (e.g. an hour on a Saturday).
	var hasWorkSessionsToFlex int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('work_sessions') WHERE name = 'to_flex'`).Scan(&hasWorkSessionsToFlex); err != nil {
		return fmt.Errorf("check work_sessions to_flex column: %w", err)
	}
	if hasWorkSessionsToFlex == 0 {
		if _, err := db.Exec(`ALTER TABLE work_sessions ADD COLUMN to_flex INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add work_sessions to_flex column: %w", err)
		}
	}

	// Add internal_hourly_rate to salary_config (Hytte-0rlp): separate billable rate
	// for internal hours (meetings/admin) used in commission calculation.
	var hasSalaryConfigInternalRate int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('salary_config') WHERE name = 'internal_hourly_rate'`).Scan(&hasSalaryConfigInternalRate); err != nil {
		return fmt.Errorf("check salary_config internal_hourly_rate column: %w", err)
	}
	if hasSalaryConfigInternalRate == 0 {
		if _, err := db.Exec(`ALTER TABLE salary_config ADD COLUMN internal_hourly_rate REAL NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add salary_config internal_hourly_rate column: %w", err)
		}
	}

	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS salary_trekktabell_data (
		table_number TEXT NOT NULL,
		year INTEGER NOT NULL,
		income INTEGER NOT NULL,
		tax INTEGER NOT NULL,
		PRIMARY KEY (table_number, year, income)
	)`); err != nil {
		return fmt.Errorf("create salary_trekktabell_data: %w", err)
	}

	// Per-user, per-month trekktabell assignment. Determines which table_number
	// applies when looking up the preliminary withholding for a given salary
	// record month. Rows are keyed by the work month (YYYY-MM) the record
	// represents — NOT by the payslip date — because the Hytte record model
	// stores hours by work month and the tax lookup happens at that layer.
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS salary_trekktabell_assignments (
		user_id        INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		effective_from TEXT    NOT NULL,
		table_number   TEXT    NOT NULL,
		PRIMARY KEY (user_id, effective_from)
	)`); err != nil {
		return fmt.Errorf("create salary_trekktabell_assignments: %w", err)
	}

	var hasSalaryConfigTaxableBenefits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('salary_config') WHERE name='taxable_benefits'`).Scan(&hasSalaryConfigTaxableBenefits); err != nil {
		return fmt.Errorf("check salary_config taxable_benefits column: %w", err)
	}
	if hasSalaryConfigTaxableBenefits == 0 {
		if _, err := db.Exec(`ALTER TABLE salary_config ADD COLUMN taxable_benefits REAL NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add salary_config taxable_benefits column: %w", err)
		}
	}

	// Add session_id column to chat_conversations table (Hytte-6707).
	var hasChatSessionID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('chat_conversations') WHERE name = 'session_id'`).Scan(&hasChatSessionID); err != nil {
		return fmt.Errorf("check chat_conversations session_id column: %w", err)
	}
	if hasChatSessionID == 0 {
		if _, err := db.Exec(`ALTER TABLE chat_conversations ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add chat_conversations session_id column: %w", err)
		}
	}

	// Add target_date column to stride_notes table (Hytte-y9xg).
	// Allows users to assign notes to a specific date for contextual evaluation.
	var hasTargetDate int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_notes') WHERE name = 'target_date'`).Scan(&hasTargetDate); err != nil {
		return fmt.Errorf("check stride_notes target_date column: %w", err)
	}
	if hasTargetDate == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_notes ADD COLUMN target_date TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add stride_notes target_date column: %w", err)
		}
		// Backfill existing rows: set target_date to the date portion of created_at.
		if _, err := db.Exec(`UPDATE stride_notes SET target_date = SUBSTR(created_at, 1, 10) WHERE target_date = ''`); err != nil {
			return fmt.Errorf("backfill stride_notes target_date: %w", err)
		}
	}

	// Add consumed_at and consumed_by columns to stride_notes table (Hytte-4xnx).
	// Tracks when and by what process a note was consumed (e.g. weekly plan generation).
	var hasConsumedAt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_notes') WHERE name = 'consumed_at'`).Scan(&hasConsumedAt); err != nil {
		return fmt.Errorf("check stride_notes consumed_at column: %w", err)
	}
	if hasConsumedAt == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_notes ADD COLUMN consumed_at TEXT`); err != nil {
			return fmt.Errorf("add stride_notes consumed_at column: %w", err)
		}
	}
	var hasConsumedBy int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_notes') WHERE name = 'consumed_by'`).Scan(&hasConsumedBy); err != nil {
		return fmt.Errorf("check stride_notes consumed_by column: %w", err)
	}
	if hasConsumedBy == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_notes ADD COLUMN consumed_by TEXT`); err != nil {
			return fmt.Errorf("add stride_notes consumed_by column: %w", err)
		}
	}

	// Add scope column to stride_notes table (Hytte-0vgd).
	// Routes notes to a specific consumer: 'any' (default, current behaviour),
	// 'nightly' (only the workout evaluation), or 'weekly' (only weekly plan generation).
	var hasScope int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_notes') WHERE name = 'scope'`).Scan(&hasScope); err != nil {
		return fmt.Errorf("check stride_notes scope column: %w", err)
	}
	if hasScope == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_notes ADD COLUMN scope TEXT NOT NULL DEFAULT 'any'`); err != nil {
			return fmt.Errorf("add stride_notes scope column: %w", err)
		}
	}

	// Add race_id FK column to workouts table (Hytte-im9y).
	// Links a workout to a stride_races entry when the workout is a race result.
	var hasRaceID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('workouts') WHERE name = 'race_id'`).Scan(&hasRaceID); err != nil {
		return fmt.Errorf("check workouts race_id column: %w", err)
	}
	if hasRaceID == 0 {
		if _, err := db.Exec(`ALTER TABLE workouts ADD COLUMN race_id INTEGER REFERENCES stride_races(id) ON DELETE SET NULL`); err != nil {
			return fmt.Errorf("add workouts race_id column: %w", err)
		}
	}

	// Add session_id column to homework_conversations table (Hytte-lr5n).
	var hasHomeworkSessionID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('homework_conversations') WHERE name = 'session_id'`).Scan(&hasHomeworkSessionID); err != nil {
		return fmt.Errorf("check homework_conversations session_id column: %w", err)
	}
	if hasHomeworkSessionID == 0 {
		if _, err := db.Exec(`ALTER TABLE homework_conversations ADD COLUMN session_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add homework_conversations session_id column: %w", err)
		}
	}

	// Add chat_session_id column to stride_plans table (Hytte-78qv).
	// Stores the Claude CLI session ID for --resume continuity within a plan week's chat.
	var hasStrideChatSessionID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_plans') WHERE name = 'chat_session_id'`).Scan(&hasStrideChatSessionID); err != nil {
		return fmt.Errorf("check stride_plans chat_session_id column: %w", err)
	}
	if hasStrideChatSessionID == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_plans ADD COLUMN chat_session_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add stride_plans chat_session_id column: %w", err)
		}
	}

	// Add chat_session_msg_floor column to stride_plans table (Hytte-tmye).
	// Records the highest chat message id present when the Claude session was
	// last reset, so the auto-reset size estimate only counts messages added
	// since that reset (the fresh native session replays only those). Without
	// this floor the estimate would count the full, never-trimmed history and
	// reset on every turn once the thread first crossed the threshold.
	var hasStrideChatMsgFloor int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_plans') WHERE name = 'chat_session_msg_floor'`).Scan(&hasStrideChatMsgFloor); err != nil {
		return fmt.Errorf("check stride_plans chat_session_msg_floor column: %w", err)
	}
	if hasStrideChatMsgFloor == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_plans ADD COLUMN chat_session_msg_floor INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add stride_plans chat_session_msg_floor column: %w", err)
		}
	}

	// Add macro_week_id column to stride_plans table (Hytte-ifjr2.1).
	// Links a generated 7-day plan back to the macro plan week it materialises.
	// ON DELETE SET NULL so regenerating a macro block leaves the weekly plans
	// intact, just unlinked.
	var hasStrideMacroWeekID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_plans') WHERE name = 'macro_week_id'`).Scan(&hasStrideMacroWeekID); err != nil {
		return fmt.Errorf("check stride_plans macro_week_id column: %w", err)
	}
	if hasStrideMacroWeekID == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_plans ADD COLUMN macro_week_id INTEGER REFERENCES stride_macro_weeks(id) ON DELETE SET NULL`); err != nil {
			return fmt.Errorf("add stride_plans macro_week_id column: %w", err)
		}
	}

	// Add adjustment_summary column to stride_plans table (Hytte-ifjr2.1).
	// AI-authored coach prose explaining how the week deviates from the macro
	// week's target — encrypted at rest like the other Stride prose columns.
	var hasStrideAdjustmentSummary int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('stride_plans') WHERE name = 'adjustment_summary'`).Scan(&hasStrideAdjustmentSummary); err != nil {
		return fmt.Errorf("check stride_plans adjustment_summary column: %w", err)
	}
	if hasStrideAdjustmentSummary == 0 {
		if _, err := db.Exec(`ALTER TABLE stride_plans ADD COLUMN adjustment_summary TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add stride_plans adjustment_summary column: %w", err)
		}
	}

	// Add best_streak column to math_sessions (Hytte-ev5d): stores the longest
	// consecutive-correct run per session so achievements can compute the true
	// all-time max streak without scanning math_attempts on every request.
	var hasMathSessionsBestStreak int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('math_sessions') WHERE name = 'best_streak'`).Scan(&hasMathSessionsBestStreak); err != nil {
		return fmt.Errorf("check math_sessions best_streak column: %w", err)
	}
	if hasMathSessionsBestStreak == 0 {
		if _, err := db.Exec(`ALTER TABLE math_sessions ADD COLUMN best_streak INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add math_sessions best_streak column: %w", err)
		}
	}

	// Add label_hmac to task_tags (Hytte-u49p): deterministic per-user lookup key
	// so concurrent tag creates hit the unique index rather than inserting duplicate
	// encrypted rows (random nonces make label_enc non-deterministic).
	var hasTaskTagLabelHmac int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('task_tags') WHERE name = 'label_hmac'`).Scan(&hasTaskTagLabelHmac); err != nil {
		return fmt.Errorf("check task_tags label_hmac column: %w", err)
	}
	if hasTaskTagLabelHmac == 0 {
		if _, err := db.Exec(`ALTER TABLE task_tags ADD COLUMN label_hmac TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add task_tags label_hmac column: %w", err)
		}
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_task_tags_user_label_hmac ON task_tags(user_id, label_hmac) WHERE label_hmac != ''`); err != nil {
		return fmt.Errorf("create task_tags label_hmac index: %w", err)
	}

	// Add processing_started_at to pokemon_scan_jobs (Hytte-sx2t): stamped when
	// the worker claims a row (queued → processing) so the cleanup pass can
	// distinguish a job that has been processing for 5 minutes from one that was
	// merely created 5 minutes ago and is still queued.
	var hasPokemonProcessingStartedAt int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('pokemon_scan_jobs') WHERE name = 'processing_started_at'`).Scan(&hasPokemonProcessingStartedAt); err != nil {
		return fmt.Errorf("check pokemon_scan_jobs processing_started_at column: %w", err)
	}
	if hasPokemonProcessingStartedAt == 0 {
		if _, err := db.Exec(`ALTER TABLE pokemon_scan_jobs ADD COLUMN processing_started_at TIMESTAMP`); err != nil {
			return fmt.Errorf("add pokemon_scan_jobs processing_started_at column: %w", err)
		}
	}

	// Add printed_total to pokemon_sets (Hytte-9b24): the denominator on the
	// printed card (e.g. "021/142") is the set's printed_total, not total_cards
	// (which includes secret rares). Persisting it lets searches like
	// "021/142" and the scan worker's denominator disambiguation work.
	var hasPrintedTotal int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('pokemon_sets') WHERE name = 'printed_total'`).Scan(&hasPrintedTotal); err != nil {
		return fmt.Errorf("check pokemon_sets printed_total column: %w", err)
	}
	if hasPrintedTotal == 0 {
		if _, err := db.Exec(`ALTER TABLE pokemon_sets ADD COLUMN printed_total INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add pokemon_sets printed_total column: %w", err)
		}
	}

	// Add tcgdex_id to pokemon_sets and pokemon_cards: the catalogue syncs from
	// TCGdex since pokemontcg.io was deprecated (Nov 2026). Existing rows keep
	// their pokemontcg.io-style ids (collections point at them); tcgdex_id is
	// the upstream id the sync matched them to. Empty = not matched.
	for _, table := range []string{"pokemon_sets", "pokemon_cards"} {
		var has int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('` + table + `') WHERE name = 'tcgdex_id'`).Scan(&has); err != nil {
			return fmt.Errorf("check %s tcgdex_id column: %w", table, err)
		}
		if has == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN tcgdex_id TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("add %s tcgdex_id column: %w", table, err)
			}
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_pokemon_cards_tcgdex ON pokemon_cards(tcgdex_id) WHERE tcgdex_id != ''`); err != nil {
		return fmt.Errorf("create pokemon_cards tcgdex_id index: %w", err)
	}

	// Marketplace ids for buying singles: cm_product_id is the card's
	// Cardmarket idProduct (daily price file + deep links), tcgplayer_id is
	// TCGplayer's productId, which Norwegian Shopify shops tag their singles
	// with. Both come from TCGdex card details; 0 = unknown.
	for _, col := range []string{"cm_product_id", "tcgplayer_id"} {
		var has int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('pokemon_cards') WHERE name = ?`, col).Scan(&has); err != nil {
			return fmt.Errorf("check pokemon_cards %s column: %w", col, err)
		}
		if has == 0 {
			if _, err := db.Exec(`ALTER TABLE pokemon_cards ADD COLUMN ` + col + ` INTEGER NOT NULL DEFAULT 0`); err != nil {
				return fmt.Errorf("add pokemon_cards %s column: %w", col, err)
			}
		}
	}

	// set_code is the set's code printed on cards ("POR"), used for decklist
	// style exports (Cardmarket wants lists). From TCGdex; '' = unknown.
	var hasSetCode int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('pokemon_sets') WHERE name = 'set_code'`).Scan(&hasSetCode); err != nil {
		return fmt.Errorf("check pokemon_sets set_code column: %w", err)
	}
	if hasSetCode == 0 {
		if _, err := db.Exec(`ALTER TABLE pokemon_sets ADD COLUMN set_code TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add pokemon_sets set_code column: %w", err)
		}
	}

	// Buying singles: the sets a user is completing, the shops we check, the
	// shop collection that holds each set's singles, and the offers found.
	if _, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS pokemon_wanted_sets (
			user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			set_id     TEXT NOT NULL REFERENCES pokemon_sets(id) ON DELETE CASCADE,
			created_at TIMESTAMP NOT NULL,
			PRIMARY KEY (user_id, set_id)
		);
		CREATE TABLE IF NOT EXISTS pokemon_shops (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			name            TEXT NOT NULL,
			base_url        TEXT NOT NULL UNIQUE,
			shipping_nok    REAL NOT NULL DEFAULT 0,
			free_over_nok   REAL NOT NULL DEFAULT 0,
			enabled         INTEGER NOT NULL DEFAULT 1,
			last_checked_at TIMESTAMP,
			last_error      TEXT NOT NULL DEFAULT '',
			created_at      TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS pokemon_shop_collections (
			shop_id    INTEGER NOT NULL REFERENCES pokemon_shops(id) ON DELETE CASCADE,
			set_id     TEXT NOT NULL REFERENCES pokemon_sets(id) ON DELETE CASCADE,
			handle     TEXT NOT NULL DEFAULT '',
			checked_at TIMESTAMP NOT NULL,
			PRIMARY KEY (shop_id, set_id)
		);
		CREATE TABLE IF NOT EXISTS pokemon_shop_offers (
			shop_id    INTEGER NOT NULL REFERENCES pokemon_shops(id) ON DELETE CASCADE,
			variant_id TEXT NOT NULL,
			card_id    TEXT NOT NULL REFERENCES pokemon_cards(id) ON DELETE CASCADE,
			title      TEXT NOT NULL DEFAULT '',
			print      TEXT NOT NULL DEFAULT '',
			condition  TEXT NOT NULL DEFAULT '',
			price_nok  REAL NOT NULL,
			available  INTEGER NOT NULL DEFAULT 0,
			url        TEXT NOT NULL DEFAULT '',
			checked_at TIMESTAMP NOT NULL,
			PRIMARY KEY (shop_id, variant_id)
		);
		CREATE INDEX IF NOT EXISTS idx_pokemon_shop_offers_card ON pokemon_shop_offers(card_id);
		-- Dommedag: weekday-of-a-date practice (Conway's Doomsday method).
		-- level 1–5; drill names the single-step drill on level 2.
		CREATE TABLE IF NOT EXISTS doomsday_attempts (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			level       INTEGER NOT NULL,
			drill       TEXT NOT NULL DEFAULT '',
			date        TEXT NOT NULL,
			answer      INTEGER NOT NULL,
			correct     INTEGER NOT NULL,
			response_ms INTEGER NOT NULL,
			hints       INTEGER NOT NULL DEFAULT 0,
			slip        TEXT NOT NULL DEFAULT '',
			created_at  TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_doomsday_attempts_user ON doomsday_attempts(user_id, level, created_at);

		-- Gangesprint: mental multiplication of two numbers between 10 and 100.
		-- technique is the easiest one for the pair; answer -1 = time ran out.
		CREATE TABLE IF NOT EXISTS multiply_attempts (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			level       INTEGER NOT NULL,
			technique   TEXT NOT NULL,
			a           INTEGER NOT NULL,
			b           INTEGER NOT NULL,
			answer      INTEGER NOT NULL,
			correct     INTEGER NOT NULL,
			response_ms INTEGER NOT NULL,
			hints       INTEGER NOT NULL DEFAULT 0,
			slip        TEXT NOT NULL DEFAULT '',
			created_at  TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_multiply_attempts_user ON multiply_attempts(user_id, created_at);

		-- Verksted (codename for the Christmas presents planner): people to
		-- give to, their wishes, the gifts planned per season (year), and
		-- budgets. Names and free text are encrypted.
		CREATE TABLE IF NOT EXISTS verksted_people (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			name        TEXT NOT NULL,
			grp         TEXT NOT NULL DEFAULT '',
			user_id     INTEGER REFERENCES users(id) ON DELETE SET NULL,
			roster_id   INTEGER UNIQUE,
			birth_year  INTEGER,
			sizes       TEXT NOT NULL DEFAULT '',
			notes       TEXT NOT NULL DEFAULT '',
			archived    INTEGER NOT NULL DEFAULT 0,
			created_at  TIMESTAMP NOT NULL,
			updated_at  TIMESTAMP NOT NULL
		);
		CREATE TABLE IF NOT EXISTS verksted_person_budgets (
			person_id  INTEGER NOT NULL REFERENCES verksted_people(id) ON DELETE CASCADE,
			season     INTEGER NOT NULL,
			budget_nok REAL NOT NULL DEFAULT 0,
			PRIMARY KEY (person_id, season)
		);
		CREATE TABLE IF NOT EXISTS verksted_budgets (
			season    INTEGER PRIMARY KEY,
			total_nok REAL NOT NULL DEFAULT 0
		);
		CREATE TABLE IF NOT EXISTS verksted_wishes (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			person_id   INTEGER NOT NULL REFERENCES verksted_people(id) ON DELETE CASCADE,
			title       TEXT NOT NULL,
			url         TEXT NOT NULL DEFAULT '',
			notes       TEXT NOT NULL DEFAULT '',
			price_nok   REAL NOT NULL DEFAULT 0,
			priority    INTEGER NOT NULL DEFAULT 2,
			reserved_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
			created_by  INTEGER REFERENCES users(id) ON DELETE SET NULL,
			created_at  TIMESTAMP NOT NULL,
			updated_at  TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_verksted_wishes_person ON verksted_wishes(person_id);
		CREATE TABLE IF NOT EXISTS verksted_gifts (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			season     INTEGER NOT NULL,
			title      TEXT NOT NULL,
			notes      TEXT NOT NULL DEFAULT '',
			url        TEXT NOT NULL DEFAULT '',
			shop       TEXT NOT NULL DEFAULT '',
			giver      TEXT NOT NULL DEFAULT '',
			price_nok  REAL NOT NULL DEFAULT 0,
			status     TEXT NOT NULL DEFAULT 'idea',
			wish_id    INTEGER REFERENCES verksted_wishes(id) ON DELETE SET NULL,
			created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_verksted_gifts_season ON verksted_gifts(season);
		CREATE TABLE IF NOT EXISTS verksted_gift_recipients (
			gift_id   INTEGER NOT NULL REFERENCES verksted_gifts(id) ON DELETE CASCADE,
			person_id INTEGER NOT NULL REFERENCES verksted_people(id) ON DELETE CASCADE,
			PRIMARY KEY (gift_id, person_id)
		);

		-- Cards a user has ordered but not received yet; source is free text
		-- ("Cardmarket: Kosar-Da", "Pokelageret").
		CREATE TABLE IF NOT EXISTS pokemon_singles_ordered (
			user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			card_id    TEXT NOT NULL REFERENCES pokemon_cards(id) ON DELETE CASCADE,
			source     TEXT NOT NULL DEFAULT '',
			ordered_at TIMESTAMP NOT NULL,
			PRIMARY KEY (user_id, card_id)
		);
	`); err != nil {
		return fmt.Errorf("create pokemon singles tables: %w", err)
	}

	// Add page_id FK to pokemon_scan_jobs (Hytte-3zej): nullable parent link so
	// children of a /scans/page upload can be grouped under one
	// pokemon_scan_pages row while the single-card /scans/queue path keeps
	// page_id = NULL. Worker pipeline is unchanged — page_id is metadata only.
	var hasPokemonScanJobsPageID int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('pokemon_scan_jobs') WHERE name = 'page_id'`).Scan(&hasPokemonScanJobsPageID); err != nil {
		return fmt.Errorf("check pokemon_scan_jobs page_id column: %w", err)
	}
	if hasPokemonScanJobsPageID == 0 {
		if _, err := db.Exec(`ALTER TABLE pokemon_scan_jobs ADD COLUMN page_id INTEGER REFERENCES pokemon_scan_pages(id) ON DELETE SET NULL`); err != nil {
			return fmt.Errorf("add pokemon_scan_jobs page_id column: %w", err)
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_pokemon_scan_jobs_page ON pokemon_scan_jobs(page_id) WHERE page_id IS NOT NULL`); err != nil {
		return fmt.Errorf("create pokemon_scan_jobs page_id index: %w", err)
	}

	// Add edit/soft-delete tombstone columns to family_chat_messages (Hytte-f0tw).
	// Each is nullable so legacy rows continue to behave as non-edited / non-deleted.
	// meta_json (Hytte-bgvt) carries the client-supplied opaque JSON blob used to
	// persist the precomputed waveform + duration of voice notes; encrypted at
	// rest like body via internal/encryption.
	familyChatMsgCols := []struct {
		name string
		ddl  string
	}{
		{"edited_at", `ALTER TABLE family_chat_messages ADD COLUMN edited_at TEXT`},
		{"deleted_at", `ALTER TABLE family_chat_messages ADD COLUMN deleted_at TEXT`},
		{"deleted_by", `ALTER TABLE family_chat_messages ADD COLUMN deleted_by INTEGER REFERENCES users(id) ON DELETE SET NULL`},
		{"meta_json", `ALTER TABLE family_chat_messages ADD COLUMN meta_json TEXT`},
	}
	for _, col := range familyChatMsgCols {
		var present int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('family_chat_messages') WHERE name = ?`,
			col.name,
		).Scan(&present); err != nil {
			return fmt.Errorf("check family_chat_messages %s column: %w", col.name, err)
		}
		if present == 0 {
			if _, err := db.Exec(col.ddl); err != nil {
				return fmt.Errorf("add family_chat_messages %s column: %w", col.name, err)
			}
		}
	}

	// Add kind column to family_chat_calls (Hytte-hob4): distinguishes voice
	// calls from video calls so the conversation log can render the correct
	// icon. Existing rows default to 'voice' since video predates this column.
	var hasCallKind int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('family_chat_calls') WHERE name = 'kind'`).Scan(&hasCallKind); err != nil {
		return fmt.Errorf("check family_chat_calls kind column: %w", err)
	}
	if hasCallKind == 0 {
		if _, err := db.Exec(`ALTER TABLE family_chat_calls ADD COLUMN kind TEXT NOT NULL DEFAULT 'voice'`); err != nil {
			return fmt.Errorf("add family_chat_calls kind column: %w", err)
		}
	}

	// Livestream v2 columns on live_sessions: per-broadcast options chosen on
	// the Go live screen, the share-link token hash (SHA-256, empty = no link),
	// and the broadcaster's last reported battery + connection state.
	liveSessionCols := []struct {
		name string
		ddl  string
	}{
		{"notify", `ALTER TABLE live_sessions ADD COLUMN notify INTEGER NOT NULL DEFAULT 0`},
		{"record", `ALTER TABLE live_sessions ADD COLUMN record INTEGER NOT NULL DEFAULT 0`},
		{"location", `ALTER TABLE live_sessions ADD COLUMN location INTEGER NOT NULL DEFAULT 0`},
		{"share_token_hash", `ALTER TABLE live_sessions ADD COLUMN share_token_hash TEXT NOT NULL DEFAULT ''`},
		{"battery_level", `ALTER TABLE live_sessions ADD COLUMN battery_level REAL`},
		{"battery_charging", `ALTER TABLE live_sessions ADD COLUMN battery_charging INTEGER NOT NULL DEFAULT 0`},
		{"publisher_state", `ALTER TABLE live_sessions ADD COLUMN publisher_state TEXT NOT NULL DEFAULT ''`},
	}
	for _, col := range liveSessionCols {
		var present int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('live_sessions') WHERE name = ?`,
			col.name,
		).Scan(&present); err != nil {
			return fmt.Errorf("check live_sessions %s column: %w", col.name, err)
		}
		if present == 0 {
			if _, err := db.Exec(col.ddl); err != nil {
				return fmt.Errorf("add live_sessions %s column: %w", col.name, err)
			}
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_live_sessions_share ON live_sessions(share_token_hash) WHERE share_token_hash != ''`); err != nil {
		return fmt.Errorf("create live_sessions share index: %w", err)
	}

	// Add first_seen_at to shop_offers (Hytte-x043y): when an offer was first
	// inserted (fetched_at is refreshed on every sync). The watchlist notify
	// pass retries recent arrivals that quiet hours or a failed send held
	// back. Rows that predate the column keep '' and are never "recent".
	var hasFirstSeen int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('shop_offers') WHERE name = 'first_seen_at'`).Scan(&hasFirstSeen); err != nil {
		return fmt.Errorf("check shop_offers first_seen_at column: %w", err)
	}
	if hasFirstSeen == 0 {
		if _, err := db.Exec(`ALTER TABLE shop_offers ADD COLUMN first_seen_at TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add shop_offers first_seen_at column: %w", err)
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_shop_offers_first_seen ON shop_offers(first_seen_at)`); err != nil {
		return fmt.Errorf("create shop_offers first_seen_at index: %w", err)
	}

	// Add sign-in metadata to sessions (Hytte-8mg76): the user agent and client
	// IP recorded when the session was created, so the data export can tell a
	// user which device each session came from. Both are encrypted at rest;
	// existing sessions keep the empty default.
	sessionMetaCols := []struct {
		name string
		ddl  string
	}{
		{"user_agent", `ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT ''`},
		{"ip_address", `ALTER TABLE sessions ADD COLUMN ip_address TEXT NOT NULL DEFAULT ''`},
	}
	for _, col := range sessionMetaCols {
		var present int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name = ?`,
			col.name,
		).Scan(&present); err != nil {
			return fmt.Errorf("check sessions %s column: %w", col.name, err)
		}
		if present == 0 {
			if _, err := db.Exec(col.ddl); err != nil {
				return fmt.Errorf("add sessions %s column: %w", col.name, err)
			}
		}
	}

	// Add last_seen_at to sessions (Hytte-kuij4): the last time the session made
	// an authenticated request, refreshed at most once every few minutes. Nullable
	// so existing sessions read back as "never seen" until their next request.
	var hasSessionsLastSeen int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name = 'last_seen_at'`,
	).Scan(&hasSessionsLastSeen); err != nil {
		return fmt.Errorf("check sessions last_seen_at column: %w", err)
	}
	if hasSessionsLastSeen == 0 {
		if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN last_seen_at DATETIME`); err != nil {
			return fmt.Errorf("add sessions last_seen_at column: %w", err)
		}
	}

	// Local races (Kondis terminliste import): race_events gets a scope
	// (local = within reach of home, away = a trip), the distances an event
	// offers (a local race usually has several, incl. kids' races), where it
	// starts, and where it was imported from. Existing races are trips,
	// except the home city's own (Bergen City Marathon).
	raceEventCols := []struct {
		name string
		ddl  string
	}{
		{"scope", `ALTER TABLE race_events ADD COLUMN scope TEXT NOT NULL DEFAULT 'away'`},
		{"distances", `ALTER TABLE race_events ADD COLUMN distances TEXT NOT NULL DEFAULT '[]'`},
		{"place", `ALTER TABLE race_events ADD COLUMN place TEXT NOT NULL DEFAULT ''`},
		{"lat", `ALTER TABLE race_events ADD COLUMN lat REAL`},
		{"lng", `ALTER TABLE race_events ADD COLUMN lng REAL`},
		{"source", `ALTER TABLE race_events ADD COLUMN source TEXT NOT NULL DEFAULT ''`},
		{"source_id", `ALTER TABLE race_events ADD COLUMN source_id TEXT NOT NULL DEFAULT ''`},
	}
	for _, col := range raceEventCols {
		var present int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('race_events') WHERE name = ?`, col.name).Scan(&present); err != nil {
			return fmt.Errorf("check race_events %s column: %w", col.name, err)
		}
		if present == 0 {
			if _, err := db.Exec(col.ddl); err != nil {
				return fmt.Errorf("add race_events %s column: %w", col.name, err)
			}
			if col.name == "scope" {
				if _, err := db.Exec(`UPDATE race_events SET scope = 'local' WHERE name LIKE 'Bergen City%'`); err != nil {
					return fmt.Errorf("backfill race_events scope: %w", err)
				}
			}
		}
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_race_events_source ON race_events(source, source_id) WHERE source != ''`); err != nil {
		return fmt.Errorf("create race_events source index: %w", err)
	}

	// trip_price_quotes.label: the hotel query of a hotels-only search (a
	// named hotel or an area), '' for a destination-wide search.
	var hasQuoteLabel int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('trip_price_quotes') WHERE name = 'label'`).Scan(&hasQuoteLabel); err != nil {
		return fmt.Errorf("check trip_price_quotes label column: %w", err)
	}
	if hasQuoteLabel == 0 {
		if _, err := db.Exec(`ALTER TABLE trip_price_quotes ADD COLUMN label TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add trip_price_quotes label column: %w", err)
		}
	}

	// Add nominal_m to race_results: the distance a race was billed as when
	// the course measured short or long (distance_m is what was actually run).
	// 0 = the course was the advertised distance.
	var hasNominal int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('race_results') WHERE name = 'nominal_m'`).Scan(&hasNominal); err != nil {
		return fmt.Errorf("check race_results nominal_m column: %w", err)
	}
	if hasNominal == 0 {
		if _, err := db.Exec(`ALTER TABLE race_results ADD COLUMN nominal_m INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add race_results nominal_m column: %w", err)
		}
	}

	return nil
}

// seedDefaultAIPrompts inserts the built-in prompt instruction strings for the four
// Claude analysis features. INSERT OR IGNORE ensures that any user-customized rows
// already in the table are left untouched. All inserts are wrapped in a single
// transaction so a partial failure leaves the table unchanged.
func seedDefaultAIPrompts(db *sql.DB) error {
	now := time.Now().UTC().Format(time.RFC3339)
	// Seed with empty body — the prompt_body column stores only user-added additional
	// context; the hardcoded system prompts live in settings.DefaultPromptBodies and are
	// never stored in the DB. INSERT OR IGNORE so existing custom context is preserved.
	defaults := []string{"analysis", "comparison", "training_load", "insights"}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin seed ai_prompts tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	for _, key := range defaults {
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO ai_prompts (prompt_key, prompt_body, created_at, updated_at) VALUES (?, ?, ?, ?)`,
			key, "", now, now,
		); err != nil {
			return fmt.Errorf("seed ai_prompt %q: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit seed ai_prompts tx: %w", err)
	}
	return nil
}

// encryptFieldIfPlaintext returns the encrypted value if the input is plaintext,
// or the original value if it is empty or already encrypted (has "enc:" prefix).
func encryptFieldIfPlaintext(value string) (string, bool, error) {
	if value == "" {
		return value, false, nil
	}
	if strings.HasPrefix(value, "enc:") {
		return value, false, nil
	}
	encrypted, err := encryption.EncryptField(value)
	if err != nil {
		return "", false, err
	}
	return encrypted, true, nil
}

// migrateEncryptData encrypts all existing plaintext sensitive data in-place.
// Uses a sentinel row in schema_migrations to ensure it only runs once.
func migrateEncryptData(db *sql.DB) error {
	var done int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE key = 'data_encryption_migrated'`).Scan(&done); err != nil {
		return fmt.Errorf("check encryption sentinel: %w", err)
	}
	if done > 0 {
		return nil
	}

	// Each table migration is wrapped in its own transaction for atomicity.

	// 1. notes: title, content
	if err := encryptTableColumns(db, "notes",
		"SELECT id, title, content FROM notes",
		[]string{"title", "content"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE notes SET title = ?, content = ? WHERE id = ?`, values[0], values[1], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt notes: %w", err)
	}

	// 2. lactate_tests: comment
	if err := encryptTableColumns(db, "lactate_tests",
		"SELECT id, comment FROM lactate_tests",
		[]string{"comment"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE lactate_tests SET comment = ? WHERE id = ?`, values[0], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt lactate_tests: %w", err)
	}

	// 3. lactate_test_stages: notes
	if err := encryptTableColumns(db, "lactate_test_stages",
		"SELECT id, notes FROM lactate_test_stages",
		[]string{"notes"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE lactate_test_stages SET notes = ? WHERE id = ?`, values[0], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt lactate_test_stages: %w", err)
	}

	// 4. push_subscriptions: p256dh, auth
	if err := encryptTableColumns(db, "push_subscriptions",
		"SELECT id, p256dh, auth FROM push_subscriptions",
		[]string{"p256dh", "auth"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE push_subscriptions SET p256dh = ?, auth = ? WHERE id = ?`, values[0], values[1], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt push_subscriptions: %w", err)
	}

	// 5. vapid_keys: private_key
	if err := encryptTableColumns(db, "vapid_keys",
		"SELECT id, private_key FROM vapid_keys",
		[]string{"private_key"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE vapid_keys SET private_key = ? WHERE id = ?`, values[0], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt vapid_keys: %w", err)
	}

	// 6. workout_analyses: prompt, response_json
	if err := encryptTableColumns(db, "workout_analyses",
		"SELECT id, prompt, response_json FROM workout_analyses",
		[]string{"prompt", "response_json"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE workout_analyses SET prompt = ?, response_json = ? WHERE id = ?`, values[0], values[1], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt workout_analyses: %w", err)
	}

	// 7. comparison_analyses: prompt, response_json
	if err := encryptTableColumns(db, "comparison_analyses",
		"SELECT id, prompt, response_json FROM comparison_analyses",
		[]string{"prompt", "response_json"},
		func(tx *sql.Tx, id int64, values []any) error {
			_, err := tx.Exec(`UPDATE comparison_analyses SET prompt = ?, response_json = ? WHERE id = ?`, values[0], values[1], id)
			return err
		},
	); err != nil {
		return fmt.Errorf("encrypt comparison_analyses: %w", err)
	}

	// Set sentinel to prevent re-running.
	_, err := db.Exec(`INSERT INTO schema_migrations (key, value) VALUES ('data_encryption_migrated', '1')`)
	if err != nil {
		return fmt.Errorf("set encryption sentinel: %w", err)
	}

	return nil
}

// encryptTableColumns reads rows from the given query (which must return id + N value columns),
// encrypts any plaintext values, and updates them in a single transaction.
// NULL column values are preserved as nil in the values slice passed to updateFn.
func encryptTableColumns(
	db *sql.DB,
	tableName string,
	query string,
	columnNames []string,
	updateFn func(tx *sql.Tx, id int64, values []any) error,
) error {
	rows, err := db.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()

	// Determine which rows need encryption and encrypt their values while streaming.
	type pendingUpdate struct {
		id     int64
		values []any
	}
	var pending []pendingUpdate
	for rows.Next() {
		var id int64
		nullStrings := make([]sql.NullString, len(columnNames))
		scanArgs := make([]any, len(columnNames)+1)
		scanArgs[0] = &id
		for i := range columnNames {
			scanArgs[i+1] = &nullStrings[i]
		}
		if err := rows.Scan(scanArgs...); err != nil {
			return fmt.Errorf("scan %s: %w", tableName, err)
		}

		values := make([]any, len(columnNames))
		needsUpdate := false
		for i, ns := range nullStrings {
			if !ns.Valid {
				// Leave values[i] as nil to preserve NULL on update.
				continue
			}
			result, changed, err := encryptFieldIfPlaintext(ns.String)
			if err != nil {
				return fmt.Errorf("encrypt %s.%s (id=%d): %w", tableName, columnNames[i], id, err)
			}
			values[i] = result
			if changed {
				needsUpdate = true
			}
		}

		if needsUpdate {
			pending = append(pending, pendingUpdate{id: id, values: values})
		}
	}

	if len(pending) == 0 {
		return nil
	}

	log.Printf("Encrypting %d %s rows...", len(pending), tableName)

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin %s encryption tx: %w", tableName, err)
	}
	for _, p := range pending {
		if err := updateFn(tx, p.id, p.values); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("update %s id=%d: %w", tableName, p.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s encryption: %w", tableName, err)
	}

	return nil
}
