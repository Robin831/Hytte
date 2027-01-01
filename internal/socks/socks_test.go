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
	"image/color"
	"image/draw"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Robin831/Hytte/internal/auth"
	"github.com/Robin831/Hytte/internal/db"
	"github.com/Robin831/Hytte/internal/encryption"
	"github.com/Robin831/Hytte/internal/training"
	"github.com/go-chi/chi/v5"
)

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	t.Setenv("ENCRYPTION_KEY", "sock-tests")
	encryption.ResetEncryptionKey()
	t.Cleanup(encryption.ResetEncryptionKey)
	d, err := db.Init(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for id := 1; id <= 2; id++ {
		if _, err := d.Exec("INSERT INTO users (id, google_id, email, name, picture, created_at) VALUES (?, ?, ?, 'x', '', '')", id, fmt.Sprint(id), fmt.Sprint(id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec("INSERT INTO user_preferences (user_id, key, value) VALUES (1, 'claude_enabled', 'true')"); err != nil {
		t.Fatal(err)
	}
	// Read at once instead of in the background.
	old := startReading
	startReading = func(d *sql.DB, cfg *training.ClaudeConfig, user, photo int64) {
		if cfg.Model != model {
			t.Errorf("model %s", cfg.Model)
		}
		if err := read(context.Background(), d, cfg, user, photo); err != nil {
			_, _ = d.Exec("UPDATE sock_photos SET state = 'failed' WHERE id = ?", photo)
		}
	}
	oldPrompt := runPrompt
	t.Cleanup(func() { startReading, runPrompt = old, oldPrompt })
	return d
}

func ask(t *testing.T, d *sql.DB, user int64, method, path, body string) (int, string) {
	t.Helper()
	r := chi.NewRouter()
	RegisterRoutes(r, d)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = req.WithContext(auth.ContextWithUser(req.Context(), &auth.User{ID: user}))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

type state struct {
	Photo   *Photo
	Waiting []Sock
	Pairs   int
}

func look(t *testing.T, d *sql.DB) (s state) {
	t.Helper()
	code, body := ask(t, d, 1, "GET", "/socks", "")
	if err := json.Unmarshal([]byte(body), &s); err != nil || code != 200 {
		t.Fatal(code, body, err)
	}
	return s
}

func photoBody() string {
	m := image.NewRGBA(image.Rect(0, 0, 400, 200))
	draw.Draw(m, image.Rect(0, 0, 200, 200), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	draw.Draw(m, image.Rect(200, 0, 400, 200), image.NewUniform(color.RGBA{0, 0, 255, 255}), image.Point{}, draw.Src)
	raw, _ := encodeJPEG(m)
	return `{"data":"data:image/jpeg;base64,` + base64.StdEncoding.EncodeToString(raw) + `"}`
}

func answer(s string) {
	runPrompt = func(context.Context, *training.ClaudeConfig, string, string) (string, error) { return s, nil }
}

const twoSocks = `Here: {"socks":[{"n":1,"box":[0.05,0.1,0.45,0.9],"description":"red"},{"n":2,"box":[0.55,0.1,0.95,0.9],"description":"blue"}]}`

func TestBatches_FindPartnersAmongTheWaiting(t *testing.T) {
	d := testDB(t)
	answer(twoSocks)
	if code, body := ask(t, d, 1, "POST", "/socks/photos", photoBody()); code != 202 {
		t.Fatal(code, body)
	}
	s := look(t, d)
	if s.Photo == nil || s.Photo.State != "review" || len(s.Photo.Socks) != 2 || s.Photo.Socks[0].Description != "red" {
		t.Fatalf("first photo: %+v", s.Photo)
	}
	if code, _ := ask(t, d, 1, "POST", "/socks/photos", photoBody()); code != 409 {
		t.Error("second photo before the first was settled:", code)
	}
	// The cut-out shows the right sock.
	_, pic := ask(t, d, 1, "GET", fmt.Sprintf("/socks/%d/picture", s.Photo.Socks[1].ID), "")
	m, err := jpeg.Decode(strings.NewReader(pic))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, b, _ := m.At(m.Bounds().Dx()/2, m.Bounds().Dy()/2).RGBA(); b < 0xc000 || r > 0x4000 {
		t.Error("the blue sock's picture is not blue")
	}
	if code, _ := ask(t, d, 2, "GET", fmt.Sprintf("/socks/%d/picture", s.Photo.Socks[1].ID), ""); code != 404 {
		t.Error("somebody else can see the sock:", code)
	}
	first := s.Photo
	if code, body := ask(t, d, 1, "POST", fmt.Sprintf("/socks/photos/%d/settle", first.ID), `{}`); code != 204 {
		t.Fatal(code, body)
	}
	if s = look(t, d); s.Photo != nil || len(s.Waiting) != 2 {
		t.Fatalf("after the first photo: %+v", s)
	}

	// The waiting list is newest first: 1 is blue, 2 is red.
	runPrompt = func(_ context.Context, _ *training.ClaudeConfig, prompt, path string) (string, error) {
		sheet, err := os.ReadFile(filepath.Join(filepath.Dir(path), "waiting-1.jpg"))
		if err != nil || !strings.Contains(prompt, "waiting-1.jpg") || !strings.Contains(prompt, "2 single socks") {
			t.Errorf("the waiting socks were not shown: %v", err)
		}
		if _, err := jpeg.Decode(bytes.NewReader(sheet)); err != nil {
			t.Error(err)
		}
		return `{"socks":[{"n":1,"box":[0,0,0.5,1],"description":"red again","waiting":2,"confidence":"sure"},{"n":2,"box":[0.5,0,1,1],"description":"junk"}]}`, nil
	}
	if code, body := ask(t, d, 1, "POST", "/socks/photos", photoBody()); code != 202 {
		t.Fatal(code, body)
	}
	s = look(t, d)
	red := s.Waiting[1]
	if got := s.Photo.Socks[0]; got.PartnerID != red.ID || !got.Sure || red.Description != "red" {
		t.Fatalf("suggestion %+v, want partner %+v", got, red)
	}
	settle := fmt.Sprintf(`{"pairs":[[%d,%d]],"left_out":[%d]}`, s.Photo.Socks[0].ID, red.ID, s.Photo.Socks[1].ID)
	if code, body := ask(t, d, 1, "POST", fmt.Sprintf("/socks/photos/%d/settle", s.Photo.ID), settle); code != 204 {
		t.Fatal(code, body)
	}
	if s = look(t, d); s.Pairs != 1 || len(s.Waiting) != 1 || s.Waiting[0].Description != "blue" {
		t.Errorf("after pairing: %+v", s)
	}
	if code, _ := ask(t, d, 1, "POST", fmt.Sprintf("/socks/photos/%d/settle", first.ID), `{}`); code != 409 {
		t.Error("settled twice:", code)
	}
	var left int
	if err := d.QueryRow("SELECT COUNT(*) FROM sock_photos WHERE picture != ''").Scan(&left); err != nil || left != 0 {
		t.Errorf("%d photos kept after use (%v)", left, err)
	}
}

func TestFailure_CanBeRetriedOrDropped(t *testing.T) {
	d := testDB(t)
	runPrompt = func(context.Context, *training.ClaudeConfig, string, string) (string, error) {
		return "", errors.New("limit")
	}
	ask(t, d, 1, "POST", "/socks/photos", photoBody())
	p := look(t, d).Photo
	if p == nil || p.State != "failed" {
		t.Fatalf("photo = %+v", p)
	}
	answer(twoSocks)
	if code, _ := ask(t, d, 1, "POST", fmt.Sprintf("/socks/photos/%d/retry", p.ID), ""); code != 202 || look(t, d).Photo.State != "review" {
		t.Error("retry:", code)
	}
	if code, _ := ask(t, d, 2, "DELETE", fmt.Sprintf("/socks/photos/%d", p.ID), ""); code != 404 {
		t.Error("dropped by somebody else:", code)
	}
	if code, _ := ask(t, d, 1, "DELETE", fmt.Sprintf("/socks/photos/%d", p.ID), ""); code != 204 {
		t.Error("drop:", code)
	}
	if s := look(t, d); s.Photo != nil || len(s.Waiting) != 0 {
		t.Errorf("after dropping: %+v", s)
	}
	// Hytte restarted in the middle of reading.
	if _, err := d.Exec("INSERT INTO sock_photos (user_id, state, picture, started_at) VALUES (1, 'reading', 'x', '2026-01-01T00:00:00Z')"); err != nil {
		t.Fatal(err)
	}
	if p := look(t, d).Photo; p == nil || p.State != "failed" {
		t.Errorf("stuck photo = %+v", p)
	}
}

func TestWaiting_PairAndRemoveByHand(t *testing.T) {
	d := testDB(t)
	answer(twoSocks)
	ask(t, d, 1, "POST", "/socks/photos", photoBody())
	ask(t, d, 1, "POST", fmt.Sprintf("/socks/photos/%d/settle", look(t, d).Photo.ID), `{}`)
	w := look(t, d).Waiting
	ids := fmt.Sprintf(`{"ids":[%d,%d]}`, w[0].ID, w[1].ID)
	same := fmt.Sprintf(`{"ids":[%d,%d]}`, w[0].ID, w[0].ID)
	if code, _ := ask(t, d, 1, "POST", "/socks/pair", same); code != 409 || len(look(t, d).Waiting) != 2 {
		t.Error("a sock was paired with itself:", code)
	}
	ask(t, d, 2, "POST", "/socks/remove", ids)
	if len(look(t, d).Waiting) != 2 {
		t.Error("somebody else removed the socks")
	}
	if code, _ := ask(t, d, 1, "POST", "/socks/pair", ids); code != 204 || look(t, d).Pairs != 1 {
		t.Error("pair:", code)
	}
	if code, _ := ask(t, d, 1, "POST", "/socks/pair", ids); code != http.StatusConflict {
		t.Error("paired twice:", code)
	}
}

func TestPhoto_MustBeAPicture(t *testing.T) {
	d := testDB(t)
	for _, body := range []string{`{}`, `{"data":"bm90IGEgcGljdHVyZQ=="}`, `{`} {
		if code, _ := ask(t, d, 1, "POST", "/socks/photos", body); code != 400 {
			t.Errorf("%s: %d", body, code)
		}
	}
}

func TestParseSocks_UsesEveryPartnerOnce(t *testing.T) {
	got, err := parseSocks(`{"socks":[
		{"n":1,"box":[0,0,0.1,0.1],"waiting":1,"confidence":"maybe"},
		{"n":2,"box":[0.2,0,0.3,0.1],"waiting":1,"confidence":"sure"},
		{"n":3,"box":[0.4,0,0.5,0.1],"twin":4,"confidence":"maybe"},
		{"n":4,"box":[0.6,0,0.7,0.1],"twin":3,"confidence":"maybe"},
		{"n":5,"box":[0.9,0.2,0.8,-1],"waiting":9,"twin":5,"confidence":"sure"},
		{"n":6,"box":[0.5,0.5,0.5,0.5]}]}`, 2)
	if err != nil || len(got) != 5 {
		t.Fatal(len(got), err)
	}
	if got[0].Waiting != nil || got[1].Waiting == nil || *got[1].Waiting != 1 {
		t.Error("the surer claim should win the waiting sock")
	}
	if got[2].Twin == nil || *got[2].Twin != 3 || got[3].Twin != nil {
		t.Errorf("twins: %v %v", got[2].Twin, got[3].Twin)
	}
	if got[4].Twin != nil || got[4].Waiting != nil || got[4].box != (Box{0.8, 0, 0.9, 0.2}) {
		t.Errorf("nonsense kept: %+v", got[4])
	}
	if _, err := parseSocks("sorry", 0); err == nil {
		t.Error("no JSON accepted")
	}
}
