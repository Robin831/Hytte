package push

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The push service can't read the payload, so urgency and lifetime have to
// reach it as headers; without them a call alert waits for the phone to wake.
func TestSendPush_DeliveryHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	db := setupTestDB(t)
	keys, err := GetOrCreateVAPIDKeys(db)
	if err != nil {
		t.Fatal(err)
	}
	device, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sub := &Subscription{
		Endpoint: srv.URL,
		P256dh:   base64.RawURLEncoding.EncodeToString(device.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(make([]byte, 16)),
	}
	for _, c := range []struct{ payload, ttl, urgency string }{
		{`{"title":"Anna","ttl":60,"urgency":"high"}`, "60", "high"},
		{`{"title":"Anna"}`, "86400", ""},
		{`{"title":"Anna","urgency":"bad\r\nvalue"}`, "86400", ""},
		{`plain text`, "86400", ""},
	} {
		if res := sendPush(srv.Client(), keys, sub, []byte(c.payload)); res.Err != nil || res.StatusCode != http.StatusCreated {
			t.Fatalf("%s: %+v", c.payload, res)
		}
		if got.Get("TTL") != c.ttl || got.Get("Urgency") != c.urgency {
			t.Errorf("%s: TTL=%q Urgency=%q, want %q and %q", c.payload, got.Get("TTL"), got.Get("Urgency"), c.ttl, c.urgency)
		}
	}
}
