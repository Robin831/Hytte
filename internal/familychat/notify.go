package familychat

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"

	"github.com/Robin831/Hytte/internal/auth"
	"github.com/Robin831/Hytte/internal/push"
)

// PushSenderFunc delivers a marshaled webpush payload to every push
// subscription owned by userID. Production implementations are expected to
// clean up subscriptions that respond with 410 Gone (the internal/push
// package's SendToUser already does this). Returning an error does not stop
// the wider fan-out: the caller logs and continues.
type PushSenderFunc func(userID int64, payload []byte) error

// defaultPushSender returns a PushSenderFunc backed by the internal/push
// package and the shared push HTTP client. Stale (410 Gone / 404 Not Found)
// subscriptions are deleted automatically by push.SendToUser.
func defaultPushSender(db *sql.DB) PushSenderFunc {
	return func(userID int64, payload []byte) error {
		results, err := push.SendToUser(db, push.DefaultHTTPClient, userID, payload)
		if err != nil {
			return err
		}
		for _, r := range results {
			switch {
			case r.Err != nil:
				log.Printf("familychat: push send sub=%d user=%d: %v", r.SubscriptionID, userID, r.Err)
			case r.StatusCode >= http.StatusBadRequest &&
				r.StatusCode != http.StatusNotFound &&
				r.StatusCode != http.StatusGone:
				log.Printf("familychat: push send sub=%d user=%d: unexpected status %d", r.SubscriptionID, userID, r.StatusCode)
			}
		}
		return nil
	}
}

// notificationBodyLimit caps the message preview surfaced in the push
// notification body so the banner stays within typical OS limits.
const notificationBodyLimit = 80

// truncate clips s to at most n runes (not bytes), appending an ellipsis
// when truncation occurs so the recipient can tell the message continues.
func truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}

// Notification texts, in the recipient's own language.
type notifyText struct {
	attachment, call, videoCall, groupCall, missedCall, answer string
}

var notifyTexts = map[string]notifyText{
	"en": {"Sent an attachment", "Incoming call", "Incoming video call", "Group call", "Missed call", "Answer"},
	"nb": {"Sendte et vedlegg", "Innkommende anrop", "Innkommende videoanrop", "Gruppeanrop", "Ubesvart anrop", "Svar"},
	"th": {"ส่งไฟล์แนบ", "สายเรียกเข้า", "วิดีโอคอลเรียกเข้า", "โทรกลุ่ม", "สายที่ไม่ได้รับ", "รับสาย"},
}

func textsFor(db *sql.DB, userID int64) notifyText {
	if prefs, err := auth.GetPreferences(db, userID); err == nil {
		if t, ok := notifyTexts[prefs["ui_language"]]; ok {
			return t
		}
	}
	return notifyTexts["en"]
}

func chatURL(convID int64) string { return fmt.Sprintf("/family-chat/%d", convID) }

func callTag(convID int64) string { return fmt.Sprintf("familychat-call-%d", convID) }

// notifyMembers pushes to every member of convID except one. It doesn't matter
// whether they have the chat open: a phone in a pocket can hold its connection
// for a long time, so the service worker on the device decides whether the
// conversation is really on screen. Errors are logged per recipient so one
// stale subscription can't block the others.
func notifyMembers(db *sql.DB, sender PushSenderFunc, convID, exceptID int64, build func(notifyText) push.Notification) {
	members, err := listMemberIDs(db, convID)
	if err != nil {
		log.Printf("familychat: notify: list members conv=%d: %v", convID, err)
		return
	}
	for _, uid := range members {
		if uid == exceptID {
			continue
		}
		payload, err := json.Marshal(build(textsFor(db, uid)))
		if err != nil {
			log.Printf("familychat: notify: marshal payload conv=%d: %v", convID, err)
			return
		}
		if err := sender(uid, payload); err != nil {
			log.Printf("familychat: notify: send to user=%d conv=%d: %v", uid, convID, err)
		}
	}
}

// notifyNewMessage announces a message to everyone but its sender.
func notifyNewMessage(db *sql.DB, sender PushSenderFunc, convID int64, msg *Message, senderName string) {
	if msg == nil {
		return
	}
	notifyMembers(db, sender, convID, msg.SenderUserID, func(t notifyText) push.Notification {
		body := truncate(msg.Body, notificationBodyLimit)
		if body == "" && msg.AttachmentPath != "" {
			body = t.attachment
		}
		return push.Notification{
			Title:   senderName,
			Body:    body,
			URL:     chatURL(convID),
			Tag:     fmt.Sprintf("familychat-%d", convID),
			Urgency: "high",
		}
	})
}

// notifyIncomingCall rings everyone but the caller.
func notifyIncomingCall(db *sql.DB, sender PushSenderFunc, convID, callerID int64, callID, callerName, kind string, group bool) {
	notifyMembers(db, sender, convID, callerID, func(t notifyText) push.Notification {
		body := t.call
		switch {
		case group:
			body = t.groupCall
		case kind == CallKindVideo:
			body = t.videoCall
		}
		return push.Notification{
			Title: callerName,
			Body:  body,
			// callID is client-supplied, so escape it to keep the link intact.
			URL:     chatURL(convID) + "?call=" + url.QueryEscape(callID),
			Tag:     callTag(convID),
			Urgency: "high",
			TTL:     int(ringTimeout.Seconds()),
			Type:    "call",
			Actions: []push.Action{{Action: "answer", Title: t.answer}},
		}
	})
}

// notifyMissedCall replaces the ringing notification.
func notifyMissedCall(db *sql.DB, sender PushSenderFunc, convID, callerID int64, callerName string) {
	notifyMembers(db, sender, convID, callerID, func(t notifyText) push.Notification {
		return push.Notification{Title: callerName, Body: t.missedCall, URL: chatURL(convID), Tag: callTag(convID), Urgency: "high"}
	})
}

// inBackground runs a push fan-out without holding up the request, or inline
// when a test asks for that.
func inBackground(sync bool, fire func()) {
	if sync {
		fire()
		return
	}
	go func() {
		pushSem <- struct{}{}
		defer func() { <-pushSem }()
		fire()
	}()
}

// senderDisplayName returns a friendly label for the message sender. It
// prefers the stored name and falls back to the email address (used by the
// rare account with an empty display name).
func senderDisplayName(u *auth.User) string {
	if u == nil {
		return ""
	}
	if u.Name != "" {
		return u.Name
	}
	return u.Email
}
