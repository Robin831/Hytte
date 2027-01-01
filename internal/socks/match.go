package socks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/Robin831/Hytte/internal/training"
)

// runPrompt is replaced in tests.
var runPrompt = training.RunPicturePrompt

const findPrompt = `The photo shows loose socks laid out flat, often singles whose partners are missing. Find every sock in it.

%s
Then decide which socks belong together:
- "twin": another sock in the same photo that it makes a pair with.
%s- A pair means the same product: length, cuff, heel, colour, pattern, grip dots and printed text all agree. Left and right versions may mirror each other. Allow for different light, angle, folds and wear between photos.
- A person looks at every suggestion, so mention a likely partner as "maybe" even if you are not certain. Use "sure" only when a distinctive pattern, text or detail agrees.
- Leave it out when something clearly disagrees, such as the length, the stripes or the colour. Plain socks in similar colours are easily mixed up.
- Never force a pair. It is normal that most socks, or all of them, have no partner.

Answer with JSON only:
{"socks":[{"n":1,"box":[x0,y0,x1,y1],"description":"what sets it apart, at most ten words","twin":null,"waiting":null,"confidence":null}]}
n counts the socks in the photo row by row. box is in fractions (0 to 1) of the photo's width and height, tight around the sock. confidence is "sure" or "maybe" when twin or waiting is set.`

// found is a sock Claude saw in the photo.
type found struct {
	N           int       `json:"n"`
	Box         []float64 `json:"box"`
	Description string    `json:"description"`
	Twin        *int      `json:"twin"`
	Waiting     *int      `json:"waiting"`
	Confidence  string    `json:"confidence"`

	box Box
}

// findSocks asks Claude for the socks in the photo and their partners, either
// in the photo or among the waiting ones (numbered from 1).
func findSocks(ctx context.Context, cfg *training.ClaudeConfig, photo []byte, waiting []image.Image) ([]found, error) {
	// A directory of its own: the call may read everything in it.
	dir, err := os.MkdirTemp("", "hytte-socks-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(path, photo, 0o600); err != nil {
		return nil, err
	}
	list, rule := "", ""
	if len(waiting) > 0 {
		pages, err := sheets(waiting)
		if err != nil {
			return nil, err
		}
		names := []string{}
		for i, page := range pages {
			name := filepath.Join(dir, fmt.Sprintf("waiting-%d.jpg", i+1))
			if err := os.WriteFile(name, page, 0o600); err != nil {
				return nil, err
			}
			names = append(names, name)
		}
		list = fmt.Sprintf("Also read these pictures: %s. They show %d single socks from earlier that are waiting for a partner, each with its number above it.\n", strings.Join(names, ", "), len(waiting))
		rule = "- \"waiting\": the number of the waiting sock it makes a pair with. Compare every sock in the photo with every waiting sock.\n"
	}
	raw, err := runPrompt(ctx, cfg, fmt.Sprintf(findPrompt, list, rule), path)
	if err != nil {
		return nil, err
	}
	return parseSocks(raw, len(waiting))
}

// parseSocks keeps what makes sense: every partner is used once, the surest
// claim first, and twins must be two different socks.
func parseSocks(raw string, waiting int) ([]found, error) {
	from, to := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if from < 0 || to < from {
		return nil, errors.New("no JSON in the answer")
	}
	var r struct {
		Socks []found `json:"socks"`
	}
	if err := json.Unmarshal([]byte(raw[from:to+1]), &r); err != nil {
		return nil, fmt.Errorf("unreadable answer: %w", err)
	}
	out := []found{}
	index := map[int]int{}
	for _, s := range r.Socks {
		b, ok := clampBox(s.Box)
		if _, seen := index[s.N]; !ok || seen {
			continue
		}
		s.box = b
		if s.Confidence != "sure" {
			s.Confidence = "maybe"
		}
		index[s.N] = len(out)
		out = append(out, s)
	}

	usedWaiting, taken := map[int]bool{}, map[int]bool{}
	type pair struct{ sock, twin, waiting int }
	keep := []pair{}
	for _, level := range []string{"sure", "maybe"} {
		for i := range out {
			s := &out[i]
			if s.Confidence != level || taken[i] {
				continue
			}
			if s.Waiting != nil && *s.Waiting >= 1 && *s.Waiting <= waiting && !usedWaiting[*s.Waiting] {
				usedWaiting[*s.Waiting], taken[i] = true, true
				keep = append(keep, pair{i, -1, *s.Waiting})
				continue
			}
			if s.Twin == nil {
				continue
			}
			if j, ok := index[*s.Twin]; ok && j != i && !taken[j] {
				taken[i], taken[j] = true, true
				keep = append(keep, pair{i, j, 0})
			}
		}
	}
	for i := range out {
		out[i].Twin, out[i].Waiting = nil, nil
	}
	for _, p := range keep {
		if p.waiting > 0 {
			out[p.sock].Waiting = &p.waiting
			continue
		}
		// One side is enough; it points at the other.
		n := p.twin
		out[p.sock].Twin = &n
	}
	return out, nil
}
