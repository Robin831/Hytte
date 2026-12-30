package calendar

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Robin831/Hytte/internal/auth"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

func TestCheckAccessNoticesALostConnection(t *testing.T) {
	denied := func(reason string) error {
		return fmt.Errorf("call: %w", &googleapi.Error{Code: 403, Errors: []googleapi.ErrorItem{{Reason: reason}}})
	}
	for _, tt := range []struct {
		name string
		err  error
		lost bool
	}{
		{"token without calendar scopes", denied("insufficientPermissions"), true},
		{"grant withdrawn", fmt.Errorf("call: %w", &oauth2.RetrieveError{ErrorCode: "invalid_grant"}), true},
		{"no write access to one calendar", denied("requiredAccessLevel"), false},
		{"rate limit", denied("rateLimitExceeded"), false},
		{"Google is down", fmt.Errorf("call: %w", &oauth2.RetrieveError{ErrorCode: "server_error"}), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := setupTestDB(t)
			user := createTestUser(t, d)
			if err := auth.SaveGoogleToken(d, user.ID, &auth.GoogleToken{AccessToken: "a", RefreshToken: "r"}); err != nil {
				t.Fatal(err)
			}
			got := NewClient(d).checkAccess(user.ID, tt.err)
			if errors.Is(got, ErrNotConnected) != tt.lost || (!tt.lost && got != tt.err) {
				t.Errorf("checkAccess = %v", got)
			}
			if ok, err := auth.CalendarConnected(d, user.ID); err != nil || ok == tt.lost {
				t.Errorf("connected afterwards = %v, %v", ok, err)
			}
		})
	}
}
