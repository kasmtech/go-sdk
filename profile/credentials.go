package profile

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kasmtech/go-sdk"
)

// SetupError is a profile that cannot authenticate as configured: no URL,
// API key, secret, username or password. Its message says how to fix it.
type SetupError struct{ msg string }

func (e *SetupError) Error() string { return e.msg }

func setupf(format string, args ...any) error { return &SetupError{fmt.Sprintf(format, args...)} }

// Client returns a client for the named profile, as kcli would use it: the
// environment, then the profile, then the defaults. An empty name is the
// active profile (KCLI_PROFILE, then active_profile). opts apply after the
// profile's timeout and TLS setting. A password profile signs in, or reuses
// kcli's cached session token, and never prompts.
func Client(name string, opts ...sdk.Option) (*sdk.Client, error) {
	cfg, err := Load()
	if err != nil {
		return nil, err
	}
	r, err := cfg.Resolve(Overrides{Profile: name})
	if err != nil {
		return nil, err
	}
	store, err := OpenSecrets(Dir(), nil)
	if err != nil {
		return nil, err
	}
	opts = append([]sdk.Option{
		sdk.WithTimeout(time.Duration(r.Timeout) * time.Second),
		sdk.WithInsecureSkipVerify(!r.VerifyTLS),
	}, opts...)
	auth, err := r.Authenticator(store, nil, opts...)
	if err != nil {
		return nil, err
	}
	return sdk.New(r.URL, auth, opts...)
}

// Authenticator returns the credentials for r, with secrets from the
// environment or store:
//
//   - api_key: the key ID and its secret, as HTTP Basic.
//   - password: a session token as Bearer. The token cached in store is
//     reused until two minutes before it expires; otherwise it signs in with
//     the password from KASM_PASSWORD, the store, or prompt (nil means none),
//     and caches the new token. A token the server rejects is replaced once.
//
// opts configure the sign-in request (HTTP client, user agent, trace).
func (r *Resolved) Authenticator(store SecretStore, prompt func(username string) (string, error), opts ...sdk.Option) (sdk.Authenticator, error) {
	if r.URL == "" {
		return nil, setupf("profile %q has no URL; run `kcli config init` or set %s", r.ProfileName, EnvURL)
	}
	switch r.Auth {
	case AuthAPIKey:
		return r.apiKey(store)
	case AuthPassword:
		if r.Username == "" {
			return nil, setupf("profile %q uses password auth but has no username; run `kcli config set --username ...` or set %s", r.ProfileName, EnvUsername)
		}
		return sdk.BearerAuth{Source: &sessionSource{r: r, store: store, prompt: prompt, opts: opts}}, nil
	case AuthOIDC:
		return nil, setupf("profile %q uses auth = %q, which is not supported yet", r.ProfileName, r.Auth)
	}
	return nil, setupf("profile %q has unknown auth mode %q", r.ProfileName, r.Auth)
}

func (r *Resolved) apiKey(store SecretStore) (sdk.Authenticator, error) {
	if r.APIKey == "" {
		return nil, setupf("profile %q has no API key; run `kcli config set --api-key ...` or set %s", r.ProfileName, EnvAPIKey)
	}
	secret := r.APIKeySecret
	if secret == "" {
		var err error
		secret, err = store.Get(r.ProfileName, SecretAPIKeySecret)
		if errors.Is(err, ErrNoSecret) {
			return nil, setupf("no API key secret stored for profile %q; run `kcli config set --api-key-secret` or set %s", r.ProfileName, EnvAPIKeySecret)
		}
		if err != nil {
			return nil, fmt.Errorf("reading secret: %w", err)
		}
	}
	return sdk.APIKeyAuth{Key: r.APIKey, Secret: secret}, nil
}

// sessionMargin is how long before expiry a cached token is replaced.
const sessionMargin = 2 * time.Minute

// sessionSource supplies a password profile's session token: the cached one
// while it is valid, otherwise a fresh sign-in. The token is cached in the
// store with the username it belongs to.
type sessionSource struct {
	r      *Resolved
	store  SecretStore
	prompt func(string) (string, error)
	opts   []sdk.Option
	mu     sync.Mutex
	token  string
}

func (s *sessionSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && fresh(s.token) {
		return s.token, nil
	}
	s.token = ""
	if cached, err := s.store.Get(s.r.ProfileName, SecretSessionToken); err == nil {
		if user, tok, ok := strings.Cut(cached, "\n"); ok && user == s.r.Username && fresh(tok) {
			s.token = tok
			return tok, nil
		}
	}
	password, err := s.password()
	if err != nil {
		return "", err
	}
	sess, err := sdk.Login(ctx, s.r.URL, s.r.Username, password, s.opts...)
	if err != nil {
		return "", err
	}
	s.token = sess.Token
	// Caching is an optimisation: a store that cannot hold it costs one sign-in per process.
	_ = s.store.Set(s.r.ProfileName, SecretSessionToken, s.r.Username+"\n"+sess.Token)
	return sess.Token, nil
}

// fresh reports whether tok is usable for at least sessionMargin more. A
// token with no expiry claim is taken as fresh; the server's 401 decides.
func fresh(tok string) bool {
	exp := sdk.TokenExpiry(tok)
	return exp.IsZero() || time.Until(exp) > sessionMargin
}

// Invalidate forgets the token, cached copy included, so the next Token
// call signs in again.
func (s *sessionSource) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = ""
	_ = s.store.Delete(s.r.ProfileName, SecretSessionToken)
}

func (s *sessionSource) password() (string, error) {
	if s.r.Password != "" {
		return s.r.Password, nil
	}
	pw, err := s.store.Get(s.r.ProfileName, SecretPassword)
	if err == nil {
		return pw, nil
	}
	if !errors.Is(err, ErrNoSecret) {
		return "", fmt.Errorf("reading password: %w", err)
	}
	if s.prompt == nil {
		return "", setupf("no password stored for profile %q; run `kcli config set --password` or set %s", s.r.ProfileName, EnvPassword)
	}
	return s.prompt(s.r.Username)
}
