package familychat

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Robin831/Hytte/internal/auth"
	"github.com/Robin831/Hytte/internal/push"
)

type sentPush struct {
	userID int64
	note   push.Notification
}

func recordPushes(t *testing.T, sent *[]sentPush) PushSenderFunc {
	t.Helper()
	return func(uid int64, payload []byte) error {
		var n push.Notification
		if err := json.Unmarshal(payload, &n); err != nil {
			t.Errorf("decode push: %v", err)
		}
		*sent = append(*sent, sentPush{uid, n})
		return nil
	}
}

func callChat(t *testing.T) (*sql.DB, int64) {
	t.Helper()
	db := setupTestDB(t)
	makeUser(t, db, 1, "alice@example.com")
	makeUser(t, db, 2, "bob@example.com")
	return db, seedConversation(t, db, 1, "Family", 2)
}

func TestRingingCall_CanBeAnsweredByLatecomer(t *testing.T) {
	db, convID := callChat(t)
	hub := NewHub()
	srv := httptest.NewServer(callsRouter(t, db, hub, nil, &auth.User{ID: 1, Name: "Alice"}, true))
	defer srv.Close()
	base := fmt.Sprintf("%s/api/familychat/conversations/%d/calls/late", srv.URL, convID)
	postJSON(t, base+"/offer", `{"data":{"sdp":"v=0..."}}`)
	postJSON(t, base+"/ice", `{"data":{"candidate":"a"}}`)

	now := time.Now()
	got := hub.ringingEvents(convID, 2, now)
	if len(got) != 2 || got[0].Type != EventCallOffer || got[1].Type != EventCallICE {
		t.Fatalf("replayed = %+v, want the offer and its candidate", got)
	}
	if ev := hub.ringingEvents(convID, 1, now); ev != nil {
		t.Errorf("the caller got their own call back: %+v", ev)
	}
	if ev := hub.ringingEvents(convID, 2, now.Add(ringTimeout+time.Second)); ev != nil {
		t.Errorf("call still rings after the timeout: %+v", ev)
	}

	bob := httptest.NewServer(callsRouter(t, db, hub, nil, &auth.User{ID: 2, Name: "Bob"}, true))
	defer bob.Close()
	postJSON(t, fmt.Sprintf("%s/api/familychat/conversations/%d/calls/late/answer", bob.URL, convID), `{"data":{"sdp":"v=0..."}}`)
	if ev := hub.ringingEvents(convID, 2, now); ev != nil {
		t.Errorf("an answered call still rings: %+v", ev)
	}
}

func missedCalls(t *testing.T, db *sql.DB, convID int64) (n int) {
	t.Helper()
	msgs, err := ListMessages(db, convID, 2, ListMessagesOpts{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.MetaJSON != nil && *m.MetaJSON == `{"type":"missed_call","kind":"video"}` && m.SenderUserID == 1 {
			n++
		}
	}
	return n
}

func TestCallerHangsUp_LeavesMissedCall(t *testing.T) {
	db, convID := callChat(t)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS user_preferences (user_id INTEGER, key TEXT, value TEXT, PRIMARY KEY (user_id, key))"); err != nil {
		t.Fatal(err)
	}
	if err := auth.SetPreference(db, 2, "ui_language", "nb"); err != nil {
		t.Fatal(err)
	}
	var sent []sentPush
	srv := httptest.NewServer(callsRouter(t, db, NewHub(), recordPushes(t, &sent), &auth.User{ID: 1, Name: "Alice"}, true))
	defer srv.Close()
	base := fmt.Sprintf("%s/api/familychat/conversations/%d/calls/m1", srv.URL, convID)
	postJSON(t, base+"/offer", `{"kind":"video","data":{"sdp":"v=0..."}}`)
	postJSON(t, base+"/end", `{}`)
	postJSON(t, base+"/end", `{}`)

	if n := missedCalls(t, db, convID); n != 1 {
		t.Errorf("missed-call messages = %d, want 1", n)
	}
	if len(sent) != 2 || sent[0].note.Body != "Innkommende videoanrop" || sent[1].note.Body != "Ubesvart anrop" {
		t.Fatalf("pushes = %+v, want ringing then missed, in Norwegian", sent)
	}
	if sent[0].note.Tag != sent[1].note.Tag {
		t.Error("the missed call must replace the ringing notification")
	}
}

func TestDeclinedCall_IsNotMissed(t *testing.T) {
	db, convID := callChat(t)
	hub := NewHub()
	var sent []sentPush
	alice := httptest.NewServer(callsRouter(t, db, hub, recordPushes(t, &sent), &auth.User{ID: 1, Name: "Alice"}, true))
	defer alice.Close()
	bob := httptest.NewServer(callsRouter(t, db, hub, recordPushes(t, &sent), &auth.User{ID: 2, Name: "Bob"}, true))
	defer bob.Close()
	path := fmt.Sprintf("/api/familychat/conversations/%d/calls/d1", convID)
	postJSON(t, alice.URL+path+"/offer", `{"kind":"video","data":{"sdp":"v=0..."}}`)
	postJSON(t, bob.URL+path+"/end", `{"data":{"reason":"rejected"}}`)
	if n := missedCalls(t, db, convID); n != 0 || len(sent) != 1 {
		t.Errorf("declined call: %d missed messages, %d pushes; want 0 and 1", n, len(sent))
	}
}

func TestGiveUpRinging(t *testing.T) {
	db, convID := callChat(t)
	hub := NewHub()
	caller := hub.Subscribe(1, convID)
	defer hub.Unsubscribe(convID, caller)
	var sent []sentPush
	send := recordPushes(t, &sent)

	if err := InsertCall(db, convID, 1, "g1", CallKindVideo); err != nil {
		t.Fatal(err)
	}
	giveUpRinging(db, hub, send, convID, 1, "g1", "Alice")
	expectCallEvent(t, caller, EventCallEnd, "g1")
	giveUpRinging(db, hub, send, convID, 1, "g1", "Alice")
	if n := missedCalls(t, db, convID); n != 1 || len(sent) != 1 {
		t.Errorf("%d messages, %d pushes; want 1 and 1", n, len(sent))
	}

	if err := InsertCall(db, convID, 1, "g2", CallKindVideo); err != nil {
		t.Fatal(err)
	}
	if err := MarkAnswered(db, convID, "g2"); err != nil {
		t.Fatal(err)
	}
	giveUpRinging(db, hub, send, convID, 1, "g2", "Alice")
	if len(sent) != 1 {
		t.Error("an answered call was reported as missed")
	}
}
