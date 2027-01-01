package push

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// defaultTTL is how long the push service keeps a message for a phone that is
// switched off or offline.
const defaultTTL = 24 * 60 * 60

// Action is a button on a notification.
type Action struct {
	Action string `json:"action"`
	Title  string `json:"title"`
}

// Notification holds the payload and metadata for a push notification.
type Notification struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	Icon    string `json:"icon,omitempty"`
	URL     string `json:"url,omitempty"`
	Tag     string `json:"tag,omitempty"`
	TTL     int    `json:"ttl,omitempty"`
	Urgency string `json:"urgency,omitempty"`
	// Type "call" makes the service worker ring: it stays on screen, vibrates
	// and offers Actions.
	Type    string   `json:"type,omitempty"`
	Actions []Action `json:"actions,omitempty"`
}

// SendResult tracks the outcome of sending a push to a single subscription.
type SendResult struct {
	SubscriptionID int64
	StatusCode     int
	Err            error
}

// SendToUser sends a push notification to all of a user's subscriptions.
func SendToUser(db *sql.DB, httpClient *http.Client, userID int64, payload []byte) ([]SendResult, error) {
	keys, err := GetOrCreateVAPIDKeys(db)
	if err != nil {
		return nil, fmt.Errorf("get vapid keys: %w", err)
	}

	subs, err := GetSubscriptionsByUser(db, userID)
	if err != nil {
		return nil, fmt.Errorf("get subscriptions: %w", err)
	}

	var results []SendResult
	for _, sub := range subs {
		result := sendPush(httpClient, keys, &sub, payload)
		result.SubscriptionID = sub.ID
		results = append(results, result)

		// Remove subscriptions that are gone (410 Gone or 404 Not Found).
		if result.StatusCode == http.StatusGone || result.StatusCode == http.StatusNotFound {
			_ = DeleteSubscription(db, sub.UserID, sub.Endpoint)
		}
	}
	return results, nil
}

// sendPush delivers an encrypted push message to a single subscription endpoint
// using the Web Push protocol (RFC 8291 / RFC 8188).
func sendPush(httpClient *http.Client, vapidKeys *VAPIDKeys, sub *Subscription, payload []byte) SendResult {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}

	// Decode subscription keys.
	p256dhBytes, err := base64.RawURLEncoding.DecodeString(sub.P256dh)
	if err != nil {
		return SendResult{Err: fmt.Errorf("decode p256dh: %w", err)}
	}
	authBytes, err := base64.RawURLEncoding.DecodeString(sub.Auth)
	if err != nil {
		return SendResult{Err: fmt.Errorf("decode auth: %w", err)}
	}

	// Encrypt the payload using aes128gcm content encoding (RFC 8188).
	encrypted, localPubBytes, salt, err := encryptPayload(payload, p256dhBytes, authBytes)
	if err != nil {
		return SendResult{Err: fmt.Errorf("encrypt: %w", err)}
	}

	// Build the aes128gcm encrypted body with header.
	// Header: salt (16 bytes) + record size (4 bytes) + key ID length (1 byte) + key ID (65 bytes)
	var body bytes.Buffer
	body.Write(salt)
	recordSize := make([]byte, 4)
	// Record size per RFC 8188: maximum size of each plaintext record plus
	// the 16-byte AEAD tag. The final record can be shorter than rs.
	// Use 4096, the standard value used by Web Push implementations.
	binary.BigEndian.PutUint32(recordSize, 4096)
	body.Write(recordSize)
	body.WriteByte(byte(len(localPubBytes)))
	body.Write(localPubBytes)
	body.Write(encrypted)

	// Create VAPID JWT.
	vapidToken, err := createVAPIDToken(vapidKeys, sub.Endpoint)
	if err != nil {
		return SendResult{Err: fmt.Errorf("create vapid token: %w", err)}
	}

	req, err := http.NewRequest("POST", sub.Endpoint, &body)
	if err != nil {
		return SendResult{Err: fmt.Errorf("create request: %w", err)}
	}

	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	// The delivery settings travel in the payload; the push service can't read
	// that, so repeat them as headers. High urgency wakes a sleeping phone.
	var delivery struct {
		TTL     int    `json:"ttl"`
		Urgency string `json:"urgency"`
	}
	_ = json.Unmarshal(payload, &delivery) // not JSON: use the defaults
	if delivery.TTL <= 0 {
		delivery.TTL = defaultTTL
	}
	req.Header.Set("TTL", strconv.Itoa(delivery.TTL))
	switch delivery.Urgency {
	case "very-low", "low", "normal", "high":
		req.Header.Set("Urgency", delivery.Urgency)
	}
	req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", vapidToken, vapidKeys.PublicKey))

	resp, err := httpClient.Do(req)
	if err != nil {
		return SendResult{Err: fmt.Errorf("send request: %w", err)}
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	return SendResult{StatusCode: resp.StatusCode}
}

// encryptPayload encrypts the push payload using ECDH + HKDF + AES-128-GCM
// as specified in RFC 8291 (Message Encryption for Web Push).
func encryptPayload(payload, uaPublicBytes, authSecret []byte) (encrypted, localPubBytes, salt []byte, err error) {
	// Generate ephemeral ECDH key pair.
	curve := ecdh.P256()
	localPrivate, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate local key: %w", err)
	}
	localPubBytes = localPrivate.PublicKey().Bytes()

	// Parse the user agent's public key.
	uaPublic, err := curve.NewPublicKey(uaPublicBytes)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse ua public key: %w", err)
	}

	// ECDH shared secret.
	sharedSecret, err := localPrivate.ECDH(uaPublic)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("ecdh: %w", err)
	}

	// Generate random salt.
	salt = make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, nil, fmt.Errorf("generate salt: %w", err)
	}

	// IKM = HKDF-SHA256(auth_secret, shared_secret, "WebPush: info" || 0x00 || ua_public || local_public)
	keyInfo := append([]byte("WebPush: info\x00"), uaPublicBytes...)
	keyInfo = append(keyInfo, localPubBytes...)

	// IKM via HKDF Extract then Expand.
	ikmPRK, err := hkdf.Extract(sha256.New, sharedSecret, authSecret)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("ikm extract: %w", err)
	}
	ikm, err := hkdf.Expand(sha256.New, ikmPRK, string(keyInfo), 32)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("ikm expand: %w", err)
	}

	// CEK and Nonce share the same Extract step (secret=ikm, salt=salt).
	contentPRK, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("content extract: %w", err)
	}

	cek, err := hkdf.Expand(sha256.New, contentPRK, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cek hkdf: %w", err)
	}

	// Nonce = HKDF-SHA256(salt, ikm, "Content-Encoding: nonce" || 0x00)
	nonce, err := hkdf.Expand(sha256.New, contentPRK, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("nonce hkdf: %w", err)
	}

	// Add padding delimiter (0x02 for final record).
	padded := append(payload, 0x02)

	// Encrypt with AES-128-GCM.
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("gcm: %w", err)
	}

	encrypted = gcm.Seal(nil, nonce, padded, nil)
	return encrypted, localPubBytes, salt, nil
}

// createVAPIDToken generates a signed JWT for VAPID authentication.
func createVAPIDToken(keys *VAPIDKeys, endpoint string) (string, error) {
	privKey, err := DecodeVAPIDKeys(keys)
	if err != nil {
		return "", err
	}

	origin := extractOrigin(endpoint)

	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"aud": origin,
		"exp": time.Now().Add(12 * time.Hour).Unix(),
		"sub": "mailto:push@hytte.app",
	})

	return token.SignedString(privKey)
}

// extractOrigin returns the scheme + host from a URL string using net/url parsing.
func extractOrigin(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return rawURL
	}
	return u.Scheme + "://" + u.Host
}
