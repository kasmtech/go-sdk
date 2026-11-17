package sdk

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kasmtech/go-sdk/internal/generated"
)

// transport is what every Client method sends through: the generated
// client for the typed methods, and the same HTTP client and headers for Do.
type transport struct {
	gen  *generated.ClientWithResponses
	http *http.Client
	base string
	// editor applies the User-Agent, Accept and auth headers.
	editor func(ctx context.Context, req *http.Request) error
}

// Option configures a Client.
type Option func(*options)

type options struct {
	httpClient *http.Client
	timeout    time.Duration
	insecure   bool
	userAgent  string
	trace      io.Writer
	retries    int
}

// WithHTTPClient supplies a fully configured http.Client. Overrides WithTimeout
// and WithInsecureSkipVerify. The client is copied, not modified.
func WithHTTPClient(c *http.Client) Option { return func(o *options) { o.httpClient = c } }

// WithTimeout sets the per-request timeout on the default http.Client.
func WithTimeout(d time.Duration) Option { return func(o *options) { o.timeout = d } }

// WithInsecureSkipVerify disables TLS certificate verification on the default
// http.Client. For test deployments only.
func WithInsecureSkipVerify(skip bool) Option { return func(o *options) { o.insecure = skip } }

// WithUserAgent sets the User-Agent header on every request.
func WithUserAgent(ua string) Option { return func(o *options) { o.userAgent = ua } }

// New returns a Client for the deployment at baseURL (e.g. https://kasm.example.com).
// auth is required; a nil Authenticator is an error rather than an anonymous client.
func New(baseURL string, auth Authenticator, opts ...Option) (*Client, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, errors.New("base URL is required")
	}
	if auth == nil {
		return nil, errors.New("authenticator is required")
	}
	o := buildOptions(opts)
	hc := o.client()
	src, _ := tokenSource(auth).(RefreshingTokenSource)
	if src != nil || o.retries > 0 {
		hc.Transport = resendTransport{base: hc.Transport, src: src, retries: o.retries}
	}
	base := strings.TrimRight(baseURL, "/")
	editor := func(ctx context.Context, req *http.Request) error {
		req.Header.Set("User-Agent", o.userAgent)
		req.Header.Set("Accept", "application/json, application/problem+json")
		return auth.Authenticate(ctx, req)
	}
	gen, err := generated.NewClientWithResponses(base,
		generated.WithHTTPClient(hc),
		generated.WithRequestEditorFn(editor),
	)
	if err != nil {
		return nil, err
	}
	return newClient(&transport{gen: gen, http: hc, base: base, editor: editor}), nil
}

// tokenSource is the bearer token source of auth, whether BearerAuth was
// passed as a value or a pointer; nil for any other Authenticator.
func tokenSource(auth Authenticator) TokenSource {
	switch b := auth.(type) {
	case BearerAuth:
		return b.Source
	case *BearerAuth:
		if b != nil {
			return b.Source
		}
	}
	return nil
}

func buildOptions(opts []Option) options {
	o := options{timeout: 30 * time.Second, userAgent: "kasm-sdk-go/" + Version}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// client returns a copy of the configured http.Client, or a default one
// honouring the timeout and TLS options, with the trace hook innermost.
func (o options) client() *http.Client {
	var hc *http.Client
	if o.httpClient != nil {
		c := *o.httpClient
		hc = &c
	} else {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		if o.insecure {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // explicit opt-in
		}
		hc = &http.Client{Transport: tr, Timeout: o.timeout}
	}
	if o.trace != nil {
		hc.Transport = NewTraceTransport(hc.Transport, o.trace)
	}
	return hc
}

// BaseURL returns the deployment URL the client was built for.
func (c *Client) BaseURL() string { return c.t.base }
