package sdk

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLogin(t *testing.T) {
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	tok := "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"exp":`+itoa(exp.Unix())+`}`)) + ".s"
	reply := map[string]struct {
		status int
		body   string
	}{
		"ok":  {200, `{"outcome":"session","token":"` + tok + `","user_id":"u","is_admin":true}`},
		"bad": {401, `{"type":"about:blank","title":"Unauthorized","status":401,"detail":"Invalid username or password"}`},
		"2fa": {200, `{"outcome":"totp_required","set_two_factor":false,"allow_totp_2fa":true,"allow_webauthn_2fa":false}`},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/login" || r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		rep := reply[r.URL.Query().Get("case")]
		if rep.status == 0 {
			rep = reply[r.Header.Get("X-Case")]
		}
		if rep.status != 200 {
			w.Header().Set("Content-Type", "application/problem+json")
		}
		w.WriteHeader(rep.status)
		_, _ = w.Write([]byte(rep.body))
	}))
	defer srv.Close()
	caseClient := func(c string) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			r.Header.Set("X-Case", c)
			return http.DefaultTransport.RoundTrip(r)
		})}
	}

	s, err := Login(context.Background(), srv.URL, "a", "p", WithHTTPClient(caseClient("ok")))
	if err != nil || s.Token != tok || !s.IsAdmin || !s.Expires.Equal(exp) {
		t.Fatalf("Login = %+v, %v", s, err)
	}
	_, err = Login(context.Background(), srv.URL, "a", "p", WithHTTPClient(caseClient("bad")))
	var de *Error
	if !errors.As(err, &de) || de.Status != 401 || de.Detail != "Invalid username or password" || !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("wrong password: %#v", err)
	}
	_, err = Login(context.Background(), srv.URL, "a", "p", WithHTTPClient(caseClient("2fa")))
	if !errors.As(err, &de) || !errors.Is(err, ErrUnauthenticated) || !strings.Contains(de.Detail, "use an API key") {
		t.Fatalf("second factor: %#v", err)
	}
	if !TokenExpiry("not-a-jwt").IsZero() {
		t.Error("TokenExpiry of a non-JWT should be zero")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func itoa(n int64) string {
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
