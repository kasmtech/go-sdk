package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Session is a signed-in user's session, from Login.
type Session struct {
	Token   string // send as BearerAuth
	UserID  string
	IsAdmin bool
	// Expires is the token's expiry, from its exp claim; zero if it has none.
	Expires time.Time
}

// Login signs in with a username and password and returns the session. Its
// token authenticates as that user (BearerAuth), which the self-service
// operations require: an API key acts for no particular user.
//
// Login is password sign-in only (POST /api/auth/login). A user who must
// also give a second factor gets a TOTP or WebAuthn challenge instead of a
// session; Login reports that as an error, because a client acting for a
// person at a terminal or in a script should use an API key.
func Login(ctx context.Context, baseURL, username, password string, opts ...Option) (*Session, error) {
	const op = "auth.login.password"
	if username == "" || password == "" {
		return nil, errors.New("username and password are both required")
	}
	o := buildOptions(opts)
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/auth/login", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", o.userAgent)
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, sendError(op, err)
	}
	defer resp.Body.Close()
	data, err := readReply(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, replyError(op, resp, data, err)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: reading the reply: %w", op, err)
	}
	var out struct {
		Outcome string `json:"outcome"`
		Token   string `json:"token"`
		UserID  string `json:"user_id"`
		IsAdmin bool   `json:"is_admin"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	switch {
	case out.Outcome == "totp_required" || out.Outcome == "webauthn_required":
		return nil, &Error{
			Op: op, Status: http.StatusUnauthorized, Title: "Second factor required",
			Detail: "this user must also give a second factor (" + strings.TrimSuffix(out.Outcome, "_required") + "), which password sign-in does not do; use an API key",
		}
	case out.Token == "":
		return nil, &Error{
			Op: op, Status: http.StatusUnauthorized, Title: "Login failed",
			Detail: fmt.Sprintf("the deployment answered without a session token (outcome %q)", out.Outcome),
		}
	}
	return &Session{Token: out.Token, UserID: out.UserID, IsAdmin: out.IsAdmin, Expires: TokenExpiry(out.Token)}, nil
}

// TokenExpiry reads the exp claim of a JWT without verifying it (the server
// does that); zero if the token is not a JWT or has no exp. For deciding when
// to sign in again, never for trusting the token.
func TokenExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(int64(claims.Exp), 0)
}
