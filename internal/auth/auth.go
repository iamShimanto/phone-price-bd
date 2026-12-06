// Package auth handles admin login sessions.
//
// Session design (fixes the PetBillu multi-tab logout bug):
//   - One long-lived session token per login, stored as a cookie, shared by all
//     tabs/devices of that login. Tokens are NEVER rotated per request, so two
//     tabs acting at once cannot revoke each other.
//   - Sliding expiry (7 days): last_seen refreshes on activity, expiry extends.
//   - 5 failed logins lock the account for 15 minutes.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookie = "ppbd_session"
	SessionTTL    = 7 * 24 * time.Hour
	MaxAttempts   = 5
	LockDuration  = 15 * time.Minute
)

func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(h), err
}

func CheckPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func tokenHash(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

type User struct {
	ID       int
	Username string
	Role     string
}

// Login checks credentials, applies the lockout, and creates a session.
// Returns (user, token, error).
func Login(db *sql.DB, username, password, ua, ip string) (*User, string, error) {
	var u User
	var hash string
	var attempts int
	var lockedUntil sql.NullTime
	err := db.QueryRow(`SELECT id, username, password_hash, role, failed_attempts, locked_until
		FROM users WHERE username=$1`, username).Scan(&u.ID, &u.Username, &hash, &u.Role, &attempts, &lockedUntil)
	if err != nil {
		return nil, "", errors.New("invalid username or password")
	}
	if lockedUntil.Valid && time.Now().Before(lockedUntil.Time) {
		return nil, "", errors.New("account locked for 15 minutes after 5 failed attempts")
	}
	if !CheckPassword(hash, password) {
		_, _ = db.Exec(`UPDATE users SET failed_attempts=failed_attempts+1,
			locked_until=CASE WHEN failed_attempts+1>=$1 THEN now()+$2::interval ELSE NULL END WHERE id=$3`,
			MaxAttempts, "15 minutes", u.ID)
		return nil, "", errors.New("invalid username or password")
	}
	_, _ = db.Exec(`UPDATE users SET failed_attempts=0, locked_until=NULL WHERE id=$1`, u.ID)
	tok, err := newToken()
	if err != nil {
		return nil, "", err
	}
	_, err = db.Exec(`INSERT INTO sessions(token_hash, user_id, user_agent, ip, expires_at)
		VALUES ($1,$2,$3,$4, now()+$5::interval)`, tokenHash(tok), u.ID, ua, ip, "7 days")
	if err != nil {
		return nil, "", err
	}
	return &u, tok, nil
}

// CurrentUser returns the logged-in user for the request cookie, or nil.
func CurrentUser(db *sql.DB, r *http.Request) *User {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	var u User
	err = db.QueryRow(`SELECT u.id, u.username, u.role FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token_hash=$1 AND s.expires_at > now()`, tokenHash(c.Value)).Scan(&u.ID, &u.Username, &u.Role)
	if err != nil {
		return nil
	}
	// Sliding expiry: extend on activity (no rotation, no revocation).
	_, _ = db.Exec(`UPDATE sessions SET last_seen=now(), expires_at=now()+$1::interval WHERE token_hash=$2`, "7 days", tokenHash(c.Value))
	return &u
}

func SetSessionCookie(w http.ResponseWriter, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(SessionTTL.Seconds()),
	})
}

func ClearSession(w http.ResponseWriter, db *sql.DB, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		_, _ = db.Exec(`DELETE FROM sessions WHERE token_hash=$1`, tokenHash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1})
}
