package profile

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/kasmtech/go-sdk"
)

func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(EnvConfig, filepath.Join(dir, "config.toml"))
	t.Setenv(EnvSecretStore, "file")
	for _, e := range []string{EnvProfile, EnvURL, EnvAPIKey, EnvAPIKeySecret, EnvAuth, EnvUsername, EnvPassword, EnvOutput} {
		t.Setenv(e, "")
	}
	return dir
}

func TestClientFromProfile(t *testing.T) {
	dir := isolate(t)
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	cfg := New()
	cfg.Profiles["staging"] = Profile{URL: srv.URL, Auth: AuthAPIKey, APIKey: "k"}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenSecrets(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("staging", SecretAPIKeySecret, "s"); err != nil {
		t.Fatal(err)
	}

	c, err := Client("staging")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), sdk.Request{Operation: "x", Method: "GET", Path: "/api/x"}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Basic azpz" { // base64("k:s")
		t.Errorf("auth = %q", gotAuth)
	}
}

func TestClientReportsMissingSetup(t *testing.T) {
	isolate(t)
	cfg := New()
	cfg.Profiles["default"] = Profile{URL: "https://kasm.example.com", Auth: AuthPassword}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	_, err := Client("")
	var se *SetupError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v", err)
	}
}

func jwtExpiring(in time.Duration) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(in).Unix())))
	return "eyJhbGciOiJub25lIn0." + payload + ".sig"
}

func TestSessionTokenIsReplacedNearExpiry(t *testing.T) {
	dir := isolate(t)
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		logins++
		w.Header().Set("Content-Type", "application/json")
		// The first token is already inside the refresh margin; the second is not.
		ttl := time.Minute
		if logins > 1 {
			ttl = time.Hour
		}
		_, _ = fmt.Fprintf(w, `{"outcome":"success","token":%q,"user_id":"u"}`, jwtExpiring(ttl))
	}))
	defer srv.Close()
	store, err := OpenSecrets(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &Resolved{ProfileName: "p", URL: srv.URL, Auth: AuthPassword, Username: "u", Password: "pw"}
	auth, err := r.Authenticator(store, nil, sdk.WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	src := auth.(sdk.BearerAuth).Source
	ctx := context.Background()
	first, err := src.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := src.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	third, _ := src.Token(ctx)
	if logins != 2 || first == second || second != third {
		t.Errorf("logins = %d; tokens changed %v then %v", logins, first != second, second != third)
	}
}
