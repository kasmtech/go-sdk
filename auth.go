package sdk

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
)

// Authenticator sets the credentials on an outgoing request. Implementations
// correspond to the security schemes in the OpenAPI spec: APIKeyAuth for the
// API key (HTTP Basic) and BearerAuth for session tokens.
type Authenticator interface {
	Authenticate(ctx context.Context, req *http.Request) error
}

// APIKeyAuth is the developer API key scheme: Authorization: Basic base64(key:secret).
type APIKeyAuth struct {
	Key    string
	Secret string
}

// Authenticate implements Authenticator.
func (a APIKeyAuth) Authenticate(_ context.Context, req *http.Request) error {
	if a.Key == "" || a.Secret == "" {
		return errors.New("api key and secret are both required")
	}
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(a.Key+":"+a.Secret)))
	return nil
}

// TokenSource yields a bearer token, refreshing it if needed. golang.org/x/oauth2
// token sources satisfy this via a one-line adapter, which is how OIDC will plug in.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// RefreshingTokenSource is a TokenSource that can be told its token was
// rejected. A Client whose BearerAuth has one answers a 401 to a request
// that carried a token by calling Invalidate, taking a new token and sending
// the request once more; a request whose body cannot be replayed is not
// resent.
type RefreshingTokenSource interface {
	TokenSource
	Invalidate()
}

// StaticToken is a TokenSource for a token that is already in hand.
type StaticToken string

// Token implements TokenSource.
func (t StaticToken) Token(context.Context) (string, error) { return string(t), nil }

// BearerAuth is the user-session JWT scheme: Authorization: Bearer <token>.
type BearerAuth struct {
	Source TokenSource
}

// Authenticate implements Authenticator.
func (b BearerAuth) Authenticate(ctx context.Context, req *http.Request) error {
	if b.Source == nil {
		return errors.New("bearer auth has no token source")
	}
	tok, err := b.Source.Token(ctx)
	if err != nil {
		return err
	}
	if tok == "" {
		return errors.New("bearer token is empty")
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return nil
}
