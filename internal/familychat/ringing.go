package familychat

import (
	"database/sql"
	"log"
	"time"
)

// ringTimeout is how long a call rings before it counts as missed. The push
// that announces it expires at the same time, so a phone that was off doesn't
// ring for a call that is long over.
const ringTimeout = 60 * time.Second

// maxRingingCandidates bounds the ICE candidates kept for a ringing call.
const maxRingingCandidates = 64

// ringingCall remembers how a call was announced. Signalling is otherwise only
// relayed live, so somebody who opens the chat from the call notification
// would see nothing to answer.
type ringingCall struct {
	callID   string
	fromUser int64
	events   []Event
	until    time.Time
}

// startRinging remembers the event that announced a call.
func (h *Hub) startRinging(convID, fromUser int64, callID string, evt Event, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ringing[convID] = &ringingCall{callID: callID, fromUser: fromUser, events: []Event{evt}, until: now.Add(ringTimeout)}
}

// addRingingCandidate keeps one of the caller's ICE candidates for whoever
// opens the chat while the call still rings.
func (h *Hub) addRingingCandidate(convID, fromUser int64, callID string, evt Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.ringing[convID]; c != nil && c.callID == callID && c.fromUser == fromUser && len(c.events) <= maxRingingCandidates {
		c.events = append(c.events, evt)
	}
}

func (h *Hub) stopRinging(convID int64, callID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.ringing[convID]; c != nil && c.callID == callID {
		delete(h.ringing, convID)
	}
}

// ringingEvents returns what userID needs to answer a call that is ringing in
// the conversation right now.
func (h *Hub) ringingEvents(convID, userID int64, now time.Time) []Event {
	h.mu.RLock()
	defer h.mu.RUnlock()
	c := h.ringing[convID]
	if c == nil || c.fromUser == userID || !now.Before(c.until) {
		return nil
	}
	return append([]Event(nil), c.events...)
}

// markUnanswered turns a call that still rings into a missed one. It reports
// false when the call was answered or ended in the meantime.
func markUnanswered(db *sql.DB, convID int64, callID string) (bool, error) {
	res, err := db.Exec(`UPDATE family_chat_calls SET status = ?, ended_at = ?
		WHERE conversation_id = ? AND call_id = ? AND status = ?`,
		CallStatusMissed, time.Now().UTC().Format(timeFormat), convID, callID, CallStatusRinging)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// giveUpRinging ends a 1:1 call nobody answered: both sides stop ringing and
// the notification turns into "missed call".
func giveUpRinging(db *sql.DB, hub *Hub, sender PushSenderFunc, convID, callerID int64, callID, callerName string) {
	missed, err := markUnanswered(db, convID, callID)
	if err != nil {
		log.Printf("familychat: give up ringing conv=%d call=%s: %v", convID, callID, err)
		return
	}
	if !missed {
		return
	}
	if hub != nil {
		hub.stopRinging(convID, callID)
		// From nobody: clients ignore events they sent themselves, and the
		// caller has to hear this one too.
		payload := callRelayPayload(convID, 0, callID, nil)
		payload["status"] = CallStatusMissed
		hub.Publish(convID, Event{Type: EventCallEnd, Data: payload})
	}
	announceMissedCall(db, hub, sender, convID, callerID, callID, callerName)
}

// missedCallBody is what clients that don't know missed-call messages show;
// it is also the preview in the conversation list, so it has no language.
const missedCallBody = "📞"

// announceMissedCall leaves a "missed call" message from the caller in the
// conversation and replaces the ringing notification.
func announceMissedCall(db *sql.DB, hub *Hub, sender PushSenderFunc, convID, callerID int64, callID, callerName string) {
	kind := CallKindVoice
	if err := db.QueryRow("SELECT kind FROM family_chat_calls WHERE conversation_id = ? AND call_id = ?",
		convID, callID).Scan(&kind); err != nil {
		log.Printf("familychat: missed call kind conv=%d call=%s: %v", convID, callID, err)
	}
	meta := `{"type":"missed_call","kind":"` + NormalizeCallKind(kind) + `"}`
	msg, err := CreateMessageWithMeta(db, convID, callerID, missedCallBody, "", "", &meta)
	if err != nil {
		log.Printf("familychat: store missed call conv=%d call=%s: %v", convID, callID, err)
	} else if hub != nil {
		hub.Publish(convID, Event{Type: EventMessageNew, ID: msg.ID, Data: map[string]any{"message": msg}})
	}
	if sender != nil {
		notifyMissedCall(db, sender, convID, callerID, callerName)
	}
}

// callInitiator returns who started a call and their name.
func callInitiator(db *sql.DB, convID int64, callID string) (int64, string, error) {
	var id int64
	var name string
	err := db.QueryRow(`SELECT u.id, CASE WHEN u.name <> '' THEN u.name ELSE u.email END
		FROM family_chat_calls c JOIN users u ON u.id = c.initiator_user_id
		WHERE c.conversation_id = ? AND c.call_id = ?`, convID, callID).Scan(&id, &name)
	return id, name, err
}
