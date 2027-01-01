// Package socks finds partners for single socks. A photo of the singles left
// after a wash is compared with the ones already waiting, and a person
// confirms each suggestion. What is still single then waits for the next wash.
package socks

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Robin831/Hytte/internal/auth"
	"github.com/Robin831/Hytte/internal/encryption"
	"github.com/Robin831/Hytte/internal/training"
	"github.com/go-chi/chi/v5"
)

const (
	// model is good at telling plain socks apart and costs about an eighth of
	// the largest one; the smallest mixes up black and navy.
	model = "claude-sonnet-5-6"

	readTimeout = 4 * time.Minute
	maxPhoto    = 6 << 20
	maxPixels   = 30_000_000
	// maxWaiting is how many waiting socks a photo is compared with, newest first.
	maxWaiting = 105
)

// Photo states.
const (
	reading = "reading"
	review  = "review"
	failed  = "failed"
	done    = "done"
)

// Sock states: fresh until its photo is settled, then waiting, then paired.
const (
	fresh   = "new"
	waiting = "waiting"
	paired  = "paired"
)

// Photo is a picture being worked on.
type Photo struct {
	ID    int64  `json:"id"`
	State string `json:"state"`
	Socks []Sock `json:"socks"`
}

// Sock is one sock, with its suggested partner while it is new.
type Sock struct {
	ID          int64  `json:"id"`
	Description string `json:"description"`
	Since       string `json:"since"`
	Box         *Box   `json:"box,omitempty"`
	PartnerID   int64  `json:"partner_id,omitempty"`
	Sure        bool   `json:"sure,omitempty"`
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func seal(raw []byte) (string, error) {
	return encryption.EncryptField(base64.StdEncoding.EncodeToString(raw))
}

func unseal(enc string) ([]byte, error) {
	b64, err := encryption.DecryptField(enc)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(b64)
}

func scanSocks(rows *sql.Rows, err error) ([]Sock, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Sock{}
	for rows.Next() {
		var s Sock
		var desc, box string
		if err := rows.Scan(&s.ID, &desc, &s.Since, &box, &s.PartnerID, &s.Sure); err != nil {
			return nil, err
		}
		s.Description = encryption.DecryptLenient(desc)
		var b Box
		if json.Unmarshal([]byte(box), &b) == nil && b.valid() {
			s.Box = &b
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

const sockColumns = "SELECT id, description, added_at, box, partner_id, sure FROM socks "

func waitingSocks(ctx context.Context, db *sql.DB, userID int64) ([]Sock, error) {
	return scanSocks(db.QueryContext(ctx, sockColumns+"WHERE user_id = ? AND state = ? ORDER BY id DESC", userID, waiting))
}

// openPhoto returns the photo that is not settled yet, or nil.
func openPhoto(ctx context.Context, db *sql.DB, userID int64) (*Photo, error) {
	p := &Photo{}
	var started string
	err := db.QueryRowContext(ctx, "SELECT id, state, started_at FROM sock_photos WHERE user_id = ? AND state != ? ORDER BY id DESC LIMIT 1", userID, done).
		Scan(&p.ID, &p.State, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A restart of Hytte ends the reading without a word.
	if at, perr := time.Parse(time.RFC3339, started); p.State == reading && (perr != nil || time.Since(at) > readTimeout+time.Minute) {
		p.State = failed
	}
	p.Socks, err = scanSocks(db.QueryContext(ctx, sockColumns+"WHERE photo_id = ? AND user_id = ? AND state = ? ORDER BY id", p.ID, userID, fresh))
	return p, err
}

// read finds the socks in a photo and saves them for review.
func read(ctx context.Context, db *sql.DB, cfg *training.ClaudeConfig, userID, photoID int64) error {
	var enc string
	if err := db.QueryRowContext(ctx, "SELECT picture FROM sock_photos WHERE id = ?", photoID).Scan(&enc); err != nil {
		return err
	}
	raw, err := unseal(enc)
	if err != nil {
		return err
	}
	picture, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	singles, err := waitingSocks(ctx, db, userID)
	if err != nil {
		return err
	}
	singles = singles[:min(len(singles), maxWaiting)]
	var crops []image.Image
	for _, s := range singles {
		b, err := sockPicture(ctx, db, userID, s.ID)
		if err != nil {
			return err
		}
		m, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			return err
		}
		crops = append(crops, m)
	}
	socks, err := findSocks(ctx, cfg, raw, crops)
	if err != nil {
		return err
	}
	if len(socks) == 0 {
		return errors.New("no socks found")
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// A photo thrown away meanwhile must not come back.
	res, err := tx.ExecContext(ctx, "UPDATE sock_photos SET state = ? WHERE id = ? AND state = ?", review, photoID, reading)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	ids := make([]int64, len(socks))
	for i, s := range socks {
		cut, err := crop(picture, s.box)
		if err != nil {
			return err
		}
		sealed, err := seal(cut)
		if err != nil {
			return err
		}
		desc, err := encryption.EncryptField(s.Description)
		if err != nil {
			return err
		}
		box, err := json.Marshal(s.box)
		if err != nil {
			return err
		}
		var partner int64
		if s.Waiting != nil {
			partner = singles[*s.Waiting-1].ID
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO socks (user_id, photo_id, state, description, picture, box, partner_id, sure, added_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, userID, photoID, fresh, desc, sealed, string(box), partner, s.Confidence == "sure", now())
		if err != nil {
			return err
		}
		if ids[i], err = res.LastInsertId(); err != nil {
			return err
		}
	}
	for i, s := range socks {
		if s.Twin != nil {
			if _, err := tx.ExecContext(ctx, "UPDATE socks SET partner_id = ? WHERE id = ?", ids[*s.Twin], ids[i]); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func sockPicture(ctx context.Context, db *sql.DB, userID, id int64) ([]byte, error) {
	var enc string
	if err := db.QueryRowContext(ctx, "SELECT picture FROM socks WHERE id = ? AND user_id = ?", id, userID).Scan(&enc); err != nil {
		return nil, err
	}
	return unseal(enc)
}

// startReading runs in the background; it outlives the request, which
// Cloudflare would cut off if it stayed silent too long.
var startReading = func(db *sql.DB, cfg *training.ClaudeConfig, userID, photoID int64) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		if err := read(ctx, db, cfg, userID, photoID); err != nil {
			log.Printf("socks: read photo %d: %v", photoID, err)
			if _, err := db.Exec("UPDATE sock_photos SET state = ? WHERE id = ? AND state = ?", failed, photoID, reading); err != nil {
				log.Printf("socks: mark photo %d: %v", photoID, err)
			}
		}
	}()
}

// --- handlers ---------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("socks: write reply: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func internal(w http.ResponseWriter, what string, err error) {
	log.Printf("socks: %s: %v", what, err)
	writeError(w, http.StatusInternalServerError, "something went wrong")
}

// RegisterRoutes mounts the API. The caller must require an admin, like for
// everything that uses Claude.
func RegisterRoutes(r chi.Router, db *sql.DB) {
	r.Get("/socks", listHandler(db))
	r.Post("/socks/photos", addPhotoHandler(db))
	r.Get("/socks/photos/{id}/picture", pictureHandler(db, "sock_photos"))
	r.Post("/socks/photos/{id}/retry", retryHandler(db))
	r.Post("/socks/photos/{id}/settle", settleHandler(db))
	r.Delete("/socks/photos/{id}", dropPhotoHandler(db))
	r.Get("/socks/{id}/picture", pictureHandler(db, "socks"))
	r.Post("/socks/pair", pairHandler(db))
	r.Post("/socks/remove", removeHandler(db))
}

func userID(r *http.Request) int64 { return auth.UserFromContext(r.Context()).ID }

func listHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out := struct {
			Photo   *Photo `json:"photo"`
			Waiting []Sock `json:"waiting"`
			Pairs   int    `json:"pairs"`
		}{}
		var err error
		if out.Photo, err = openPhoto(r.Context(), db, userID(r)); err == nil {
			if out.Waiting, err = waitingSocks(r.Context(), db, userID(r)); err == nil {
				err = db.QueryRowContext(r.Context(), "SELECT COUNT(*) / 2 FROM socks WHERE user_id = ? AND state = ?", userID(r), paired).Scan(&out.Pairs)
			}
		}
		if err != nil {
			internal(w, "list", err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func claudeConfig(w http.ResponseWriter, r *http.Request, db *sql.DB) *training.ClaudeConfig {
	cfg, err := training.LoadClaudeConfig(db, userID(r))
	if err != nil {
		internal(w, "load Claude settings", err)
		return nil
	}
	if !cfg.Enabled {
		writeError(w, http.StatusConflict, "claude is not enabled")
		return nil
	}
	cfg.Model = model
	return cfg
}

func addPhotoHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Data string `json:"data"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxPhoto*3/2)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "the photo could not be read")
			return
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(in.Data, "data:image/jpeg;base64,"))
		size, serr := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || serr != nil || len(raw) > maxPhoto || size.Width*size.Height > maxPixels {
			writeError(w, http.StatusBadRequest, "the photo could not be read")
			return
		}
		cfg := claudeConfig(w, r, db)
		if cfg == nil {
			return
		}
		sealed, err := seal(raw)
		if err != nil {
			internal(w, "save photo", err)
			return
		}
		// One at a time: the next one is compared with what this one leaves.
		res, err := db.ExecContext(r.Context(), `INSERT INTO sock_photos (user_id, state, picture, started_at)
			SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM sock_photos WHERE user_id = ? AND state != ?)`,
			userID(r), reading, sealed, now(), userID(r), done)
		if err != nil {
			internal(w, "save photo", err)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeError(w, http.StatusConflict, "finish the previous photo first")
			return
		}
		id, err := res.LastInsertId()
		if err != nil {
			internal(w, "save photo", err)
			return
		}
		startReading(db, cfg, userID(r), id)
		writeJSON(w, http.StatusAccepted, map[string]int64{"id": id})
	}
}

func photoID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id
}

func retryHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := openPhoto(r.Context(), db, userID(r))
		if err != nil {
			internal(w, "retry", err)
			return
		}
		if p == nil || p.ID != photoID(r) || p.State != failed {
			writeError(w, http.StatusConflict, "nothing to try again")
			return
		}
		cfg := claudeConfig(w, r, db)
		if cfg == nil {
			return
		}
		if _, err := db.ExecContext(r.Context(), "UPDATE sock_photos SET state = ?, started_at = ? WHERE id = ?", reading, now(), p.ID); err != nil {
			internal(w, "retry", err)
			return
		}
		startReading(db, cfg, userID(r), p.ID)
		w.WriteHeader(http.StatusAccepted)
	}
}

func dropPhotoHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := openPhoto(r.Context(), db, userID(r))
		if err != nil {
			internal(w, "drop photo", err)
			return
		}
		if p == nil || p.ID != photoID(r) {
			writeError(w, http.StatusNotFound, "no such photo")
			return
		}
		if err := inTx(r.Context(), db, func(tx *sql.Tx) error {
			if _, err := tx.Exec("DELETE FROM socks WHERE photo_id = ? AND state = ?", p.ID, fresh); err != nil {
				return err
			}
			_, err := tx.Exec("DELETE FROM sock_photos WHERE id = ?", p.ID)
			return err
		}); err != nil {
			internal(w, "drop photo", err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

var errGone = errors.New("one of the socks is no longer there")

// markPaired retires two socks; only the count of pairs needs them after.
func markPaired(tx *sql.Tx, user, a, b int64) error {
	res, err := tx.Exec("UPDATE socks SET state = ?, picture = '', description = '', partner_id = 0 WHERE user_id = ? AND id IN (?, ?) AND state IN (?, ?)",
		paired, user, a, b, fresh, waiting)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 2 {
		return errGone
	}
	return nil
}

// settleHandler applies what the person decided about a photo: which socks
// are pairs and which to leave out. The rest start waiting.
func settleHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Pairs   [][2]int64 `json:"pairs"`
			LeftOut []int64    `json:"left_out"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		p, err := openPhoto(r.Context(), db, userID(r))
		if err != nil {
			internal(w, "settle", err)
			return
		}
		if p == nil || p.ID != photoID(r) || p.State != review {
			writeError(w, http.StatusConflict, "this photo is already settled")
			return
		}
		mine := map[int64]bool{}
		for _, s := range p.Socks {
			mine[s.ID] = true
		}
		for _, pair := range in.Pairs {
			if !mine[pair[0]] {
				writeError(w, http.StatusBadRequest, "unknown sock")
				return
			}
		}
		err = inTx(r.Context(), db, func(tx *sql.Tx) error {
			for _, pair := range in.Pairs {
				if err := markPaired(tx, userID(r), pair[0], pair[1]); err != nil {
					return err
				}
			}
			for _, id := range in.LeftOut {
				if _, err := tx.Exec("DELETE FROM socks WHERE id = ? AND photo_id = ? AND state = ?", id, p.ID, fresh); err != nil {
					return err
				}
			}
			if _, err := tx.Exec("UPDATE socks SET state = ?, partner_id = 0, sure = 0 WHERE photo_id = ? AND state = ?", waiting, p.ID, fresh); err != nil {
				return err
			}
			_, err := tx.Exec("UPDATE sock_photos SET state = ?, picture = '' WHERE id = ?", done, p.ID)
			return err
		})
		finish(w, "settle", err)
	}
}

func finish(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, errGone):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		internal(w, what, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// pairHandler is for pairs a person spots among the waiting socks.
func pairHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs [2]int64 `json:"ids"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		finish(w, "pair", inTx(r.Context(), db, func(tx *sql.Tx) error { return markPaired(tx, userID(r), in.IDs[0], in.IDs[1]) }))
	}
}

func removeHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		finish(w, "remove", inTx(r.Context(), db, func(tx *sql.Tx) error {
			for _, id := range in.IDs {
				if _, err := tx.Exec("DELETE FROM socks WHERE id = ? AND user_id = ? AND state = ?", id, userID(r), waiting); err != nil {
					return err
				}
			}
			return nil
		}))
	}
}

// pictureHandler serves a photo or a single sock; table is one of our own.
func pictureHandler(db *sql.DB, table string) http.HandlerFunc {
	query := fmt.Sprintf("SELECT picture FROM %s WHERE id = ? AND user_id = ? AND picture != ''", table)
	return func(w http.ResponseWriter, r *http.Request) {
		var enc string
		err := db.QueryRowContext(r.Context(), query, photoID(r), userID(r)).Scan(&enc)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "no such picture")
			return
		}
		var raw []byte
		if err == nil {
			raw, err = unseal(enc)
		}
		if err != nil {
			internal(w, "read picture", err)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
		_, _ = w.Write(raw)
	}
}
