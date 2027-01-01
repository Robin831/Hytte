package media

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Robin831/Hytte/internal/infra"
)

const (
	normalTimeout = 20 * time.Second
	// searchTimeout is for asking every indexer for releases. Cloudflare cuts
	// a silent request off after about 100 seconds.
	searchTimeout = 90 * time.Second
	maxReply      = 32 << 20
)

// Problem is why an app could not be used, in a form the page can explain.
type Problem struct {
	// Code is one of: not_configured, unreachable, front_login, login_page,
	// wrong_key, moved, not_found, rejected, unexpected.
	Code string `json:"code"`
	// Detail is extra text from the app or the network. It never contains keys.
	Detail string `json:"detail,omitempty"`
}

func (p *Problem) Error() string { return p.Code + ": " + p.Detail }

func asProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	if errors.Is(err, errNotConfigured) {
		return &Problem{Code: "not_configured"}
	}
	return &Problem{Code: "unexpected", Detail: err.Error()}
}

// httpClient never follows redirects: one would carry the keys along to
// wherever it points.
var httpClient = &http.Client{
	Transport:     infra.SafeTransport(),
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// client talks to one app.
type client struct {
	name  string
	svc   Service
	login Login
}

func newClient(ctx context.Context, db *sql.DB, name string) (*client, error) {
	c := &client{name: name}
	if err := load(ctx, db, name, &c.svc); err != nil {
		return nil, err
	}
	if c.svc.URL == "" {
		return nil, errNotConfigured
	}
	return c, load(ctx, db, login, &c.login)
}

// call sends one request and decodes the JSON reply into out (unless nil).
func (c *client) call(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	if query == nil {
		query = url.Values{}
	}
	if c.name == Sabnzbd {
		query.Set("apikey", c.svc.Key)
		query.Set("output", "json")
	}
	if _, set := ctx.Deadline(); !set {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, normalTimeout)
		defer cancel()
	}

	target := c.svc.URL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	// The hosting's own sign-in is sent only when it is asked for.
	res, err := c.send(ctx, method, target, payload, false)
	if err == nil && asksForLogin(res) && c.login.Username != "" {
		_ = res.Body.Close()
		if res, err = c.send(ctx, method, target, payload, true); err == nil && asksForLogin(res) {
			_ = res.Body.Close()
			return &Problem{Code: "front_login"}
		}
	}
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	return c.read(res, out)
}

func (c *client) send(ctx context.Context, method, target string, payload []byte, withLogin bool) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(payload))
	if err != nil {
		return nil, &Problem{Code: "unreachable", Detail: "invalid address"}
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch c.name {
	case Sonarr, Radarr:
		req.Header.Set("X-Api-Key", c.svc.Key)
	case Plex:
		req.Header.Set("X-Plex-Token", c.svc.Key)
	}
	if withLogin {
		req.SetBasicAuth(c.login.Username, c.login.Password)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		// The error's own text repeats the address, and with it SABnzbd's key.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		detail := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			detail = "no answer in time"
		}
		return nil, &Problem{Code: "unreachable", Detail: detail}
	}
	return res, nil
}

func asksForLogin(res *http.Response) bool {
	if res.StatusCode != http.StatusUnauthorized {
		return false
	}
	scheme, _, _ := strings.Cut(strings.TrimSpace(res.Header.Get("WWW-Authenticate")), " ")
	return strings.EqualFold(scheme, "basic")
}

func (c *client) read(res *http.Response, out any) error {
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReply))
	if err != nil {
		return &Problem{Code: "unreachable", Detail: "the answer was cut off"}
	}
	text := strings.TrimSpace(string(raw))
	html := strings.Contains(res.Header.Get("Content-Type"), "text/html") || strings.HasPrefix(text, "<")
	lower := strings.ToLower(text)

	switch code := res.StatusCode; {
	case code >= 300 && code < 400:
		to := ""
		if u, err := res.Location(); err == nil {
			to = u.Scheme + "://" + u.Host + u.Path
		}
		if strings.Contains(strings.ToLower(to), "login") || strings.Contains(strings.ToLower(to), "auth") {
			return &Problem{Code: "login_page", Detail: to}
		}
		return &Problem{Code: "moved", Detail: to}
	case asksForLogin(res):
		return &Problem{Code: "front_login"}
	case html && strings.Contains(lower, `type="password"`):
		return &Problem{Code: "login_page", Detail: res.Request.URL.Host}
	case code == http.StatusForbidden && !html && strings.Contains(lower, "hostname"):
		// SABnzbd only answers to host names it has been told about.
		return &Problem{Code: "rejected", Detail: text}
	case code == http.StatusUnauthorized, code == http.StatusForbidden,
		c.name == Sabnzbd && strings.Contains(lower, "api key"):
		if html {
			return &Problem{Code: "login_page", Detail: fmt.Sprintf("%s (%d)", res.Request.URL.Host, code)}
		}
		return &Problem{Code: "wrong_key"}
	case code == http.StatusNotFound && html:
		return &Problem{Code: "not_found"}
	case code >= 400:
		return &Problem{Code: "rejected", Detail: errorText(raw, code)}
	case html:
		return &Problem{Code: "not_found"}
	case out == nil || text == "":
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Problem{Code: "unexpected", Detail: "the answer was not understood"}
	}
	return nil
}

// errorText digs the human part out of an error reply from Sonarr or Radarr,
// which is an object with a message or a list of validation failures.
func errorText(raw []byte, code int) string {
	var one struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	var many []struct {
		ErrorMessage string `json:"errorMessage"`
	}
	text := ""
	if json.Unmarshal(raw, &one) == nil {
		text = one.Message + one.Error
	} else if json.Unmarshal(raw, &many) == nil {
		for _, m := range many {
			text = strings.TrimSpace(text + " " + m.ErrorMessage)
		}
	}
	if text == "" {
		return fmt.Sprintf("HTTP %d", code)
	}
	if r := []rune(text); len(r) > 300 {
		text = string(r[:300]) + "…"
	}
	return text
}
