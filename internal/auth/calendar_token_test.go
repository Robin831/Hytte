package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

type fakeGoogle struct{ scope, accessToken string }

func (f fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"id":"g-1","email":"cal@example.com","name":"Cal","picture":""}`
	if strings.HasSuffix(r.URL.Path, "/token") {
		body = `{"access_token":"` + f.accessToken + `","refresh_token":"r-` + f.accessToken + `","token_type":"Bearer","expires_in":3600,"scope":"` + f.scope + `"}`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestPlainSignInKeepsCalendarConnection(t *testing.T) {
	db := setupTestDB(t)
	user, err := UpsertUser(db, "g-1", "cal@example.com", "Cal", "")
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(g fakeGoogle) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?state=s&code=c", nil)
		req.AddCookie(&http.Cookie{Name: "oauth_state", Value: "s"})
		req = req.WithContext(context.WithValue(req.Context(), oauth2.HTTPClient, &http.Client{Transport: g}))
		rec := httptest.NewRecorder()
		GoogleCallbackHandler(db)(rec, req)
		if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/" {
			t.Fatalf("callback = %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
		}
	}
	check := func(what string, wantConnected bool, wantToken string) {
		t.Helper()
		ok, err := CalendarConnected(db, user.ID)
		if err != nil || ok != wantConnected {
			t.Fatalf("%s: connected = %v, %v", what, ok, err)
		}
		tok, err := LoadGoogleToken(db, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if tok != nil {
			got = tok.AccessToken
		}
		if got != wantToken {
			t.Fatalf("%s: token = %q, want %q", what, got, wantToken)
		}
	}
	identity := "openid https://www.googleapis.com/auth/userinfo.email https://www.googleapis.com/auth/userinfo.profile"

	signIn(fakeGoogle{identity, "plain-1"})
	check("never connected", false, "")
	signIn(fakeGoogle{identity + " " + strings.Join(CalendarScopes, " "), "calendar-1"})
	check("connected", true, "calendar-1")
	signIn(fakeGoogle{identity, "plain-2"})
	check("plain sign-in afterwards", true, "calendar-1")

	// A refresh doesn't report scopes; the recorded ones stay.
	if err := SaveGoogleToken(db, user.ID, &GoogleToken{AccessToken: "calendar-2", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	check("refreshed", true, "calendar-2")
	if tok, _ := LoadGoogleToken(db, user.ID); !GrantsCalendar(tok.Scopes) || tok.RefreshToken != "r-calendar-1" {
		t.Fatalf("refresh lost scopes or refresh token: %q", tok.Scopes)
	}

	if err := MarkCalendarRevoked(db, user.ID); err != nil {
		t.Fatal(err)
	}
	check("revoked", false, "calendar-2")
	signIn(fakeGoogle{strings.Join(CalendarScopes, " "), "calendar-3"})
	check("connected again", true, "calendar-3")
}
