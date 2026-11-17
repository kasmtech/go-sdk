package sdk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kasmtech/go-sdk/internal/generated"
)

// WithTrace writes every HTTP exchange the client makes to w, as one JSON
// TraceEntry per line, for correlating a program's calls with what the
// deployment did. It wraps the innermost transport, so a request sent twice
// (a sign-in retried after a 401) is two entries. Bodies are recorded up to
// 256 KiB with secrets redacted, failing closed: the Authorization and
// cookie headers, every JSON field and query parameter whose name looks like
// a credential (see secretField), and every body that is neither JSON that
// parses nor plain text or HTML (multipart uploads, form posts, binary
// replies, malformed JSON), which is recorded as its type and size only.
// Tracing reads at most traceCaptureLimit bytes of a body ahead of the
// transport or the caller, which get the rest as it arrives; a JSON body
// larger than that cannot be redacted, so it is recorded by its type only.
// Writes to w are serialised.
func WithTrace(w io.Writer) Option { return func(o *options) { o.trace = w } }

// NewTraceTransport returns a RoundTripper that sends through base (nil
// means http.DefaultTransport) and records each exchange to w as WithTrace
// does, for a caller that builds its own http.Client.
func NewTraceTransport(base http.RoundTripper, w io.Writer) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &traceTransport{base: base, w: w}
}

type traceTransport struct {
	base http.RoundTripper
	w    io.Writer
	mu   sync.Mutex
}

// traceBodyLimit bounds a recorded body; traceCaptureLimit, a body read to
// record it.
const (
	traceBodyLimit    = 256 << 10
	traceCaptureLimit = 4 << 20
)

// TraceEntry is one line of a trace: a request and its response, or the
// error that stopped it.
type TraceEntry struct {
	Time       string        `json:"time"`
	Method     string        `json:"method"`
	URL        string        `json:"url"`
	Status     int           `json:"status,omitempty"`
	DurationMS int64         `json:"duration_ms"`
	Error      string        `json:"error,omitempty"`
	Request    TraceMessage  `json:"request"`
	Response   *TraceMessage `json:"response,omitempty"`
}

// TraceMessage is the recorded half of an exchange.
type TraceMessage struct {
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
}

func traceHeaders(h http.Header) map[string]string {
	m := make(map[string]string, len(h))
	for k, v := range h {
		if len(v) == 0 {
			continue
		}
		if k == "Authorization" || k == "Cookie" || k == "Set-Cookie" {
			m[k] = "[redacted]"
			continue
		}
		m[k] = v[0]
	}
	return m
}

// traceSecrets are the names a trace redacts beyond the models' secret
// rule (generated.SecretName): the API key's id, which is half its
// credential, and the ziti admin identity and its private key, which the
// rule does not name.
var traceSecrets = map[string]bool{"api_key": true, "key": true, "ziti_admin_identity": true}

// secretField reports whether a JSON field or query parameter holding v is
// redacted: one the models' secret rule names (a credential of any type;
// a token, secret, password, ... unless it holds a flag or a number, such
// as force_password_reset or password_len), or one of traceSecrets.
func secretField(k string, v any) bool {
	if v == nil || isMasked(v) {
		return false
	}
	if traceSecrets[k] {
		return true
	}
	credential, ifString := generated.SecretName(k)
	switch v.(type) {
	case bool, float64, json.Number:
		return credential
	}
	return credential || ifString
}

const redacted = "[redacted]"

// masked reports a value the deployment already masked itself ("**********"),
// which is kept as is: it holds nothing, and the spec may declare it literally.
var masked = regexp.MustCompile(`^\*+$`)

func isMasked(v any) bool {
	s, ok := v.(string)
	return ok && masked.MatchString(s)
}

// redactJSON replaces the values of secret-looking fields anywhere in v,
// then every copy of a redacted string inside another string: a login URL
// (connect_url) carries the same JWT as the session_token beside it.
func redactJSON(v any) any {
	var secrets []string
	v = redactFields(v, &secrets)
	if len(secrets) == 0 {
		return v
	}
	return scrub(v, secrets)
}

// minScrubbed is the shortest secret scrubbed from other strings; shorter
// values would match ordinary text.
const minScrubbed = 8

func redactFields(v any, secrets *[]string) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if secretField(k, val) {
				if s, ok := val.(string); ok && len(s) >= minScrubbed {
					*secrets = append(*secrets, s)
				}
				t[k] = redacted
			} else {
				t[k] = redactFields(val, secrets)
			}
		}
		return t
	case []any:
		for i := range t {
			t[i] = redactFields(t[i], secrets)
		}
		return t
	}
	return v
}

func scrub(v any, secrets []string) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = scrub(val, secrets)
		}
		return t
	case []any:
		for i := range t {
			t[i] = scrub(t[i], secrets)
		}
		return t
	case string:
		for _, s := range secrets {
			t = strings.ReplaceAll(t, s, redacted)
		}
		return t
	}
	return v
}

// traceBody returns the body to record: JSON with secret fields redacted,
// plain text and HTML as they are, cut at traceBodyLimit, and for anything
// else a placeholder naming its type and size. JSON that does not parse,
// or was not read in full (more than traceCaptureLimit bytes, the rest
// unread), cannot be redacted field by field, so it gets the placeholder
// too.
func traceBody(contentType string, b []byte, whole bool) (string, bool) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	placeholder := func(what string) (string, bool) {
		if ct == "" {
			ct = "untyped"
		}
		size := fmt.Sprintf("%d bytes", len(b))
		if !whole {
			size = fmt.Sprintf("over %d bytes", traceCaptureLimit)
		}
		return fmt.Sprintf("[%s body, %s, %s]", ct, size, what), false
	}
	switch {
	case len(b) == 0:
		return "", false
	case strings.HasSuffix(ct, "json") && !whole:
		return placeholder("too large to redact, not recorded")
	case strings.HasSuffix(ct, "json"):
		var v any
		if json.Unmarshal(b, &v) != nil {
			return placeholder("not valid JSON, not recorded")
		}
		out, err := json.Marshal(redactJSON(v))
		if err != nil {
			return placeholder("not recorded")
		}
		b = out
	case ct == "text/plain" || ct == "text/html":
	default:
		return placeholder("not recorded")
	}
	if len(b) > traceBodyLimit {
		return string(b[:traceBodyLimit]), true
	}
	return string(b), !whole
}

// traceURL is u with the values of credential-looking query parameters
// redacted, by the same rule as JSON fields.
func traceURL(u *url.URL) string {
	q := u.Query()
	changed := false
	for k, vs := range q {
		for i, v := range vs {
			if secretField(k, v) {
				vs[i] = redacted
				changed = true
			}
		}
	}
	if !changed {
		return u.String()
	}
	c := *u
	c.RawQuery = q.Encode()
	return c.String()
}

func (t *traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	e := TraceEntry{Time: time.Now().UTC().Format(time.RFC3339Nano), Method: req.Method, URL: traceURL(req.URL)}
	e.Request.Headers = traceHeaders(req.Header)
	if req.Body != nil && req.Body != http.NoBody {
		b, whole, err := capture(req.Body)
		if err != nil {
			_ = req.Body.Close()
			return nil, err
		}
		e.Request.Body, e.Request.Truncated = traceBody(req.Header.Get("Content-Type"), b, whole)
		req = req.Clone(req.Context())
		req.Body = replay(b, nil, req.Body)
	}
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	e.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		e.Error = err.Error()
		t.write(e)
		return nil, err
	}
	e.Status = resp.StatusCode
	rm := &TraceMessage{Headers: traceHeaders(resp.Header)}
	b, whole, rerr := capture(resp.Body)
	if rerr != nil {
		e.Error = rerr.Error()
	}
	rm.Body, rm.Truncated = traceBody(resp.Header.Get("Content-Type"), b, whole)
	e.Response = rm
	t.write(e)
	// The caller gets the response as it arrived: what was read, then the
	// rest of the body, or, when the read failed part way, the same error,
	// so the status is not lost to the read failure.
	resp.Body = replay(b, rerr, resp.Body)
	return resp, nil
}

// capture reads r up to one byte past traceCaptureLimit, and reports
// whether that was all of it (or all there was before err).
func capture(r io.Reader) ([]byte, bool, error) {
	b, err := io.ReadAll(io.LimitReader(r, traceCaptureLimit+1))
	return b, len(b) <= traceCaptureLimit, err
}

// replay is a body that reads b and then the rest of rc, or err when the
// read of b failed; closing it closes rc.
func replay(b []byte, err error, rc io.ReadCloser) io.ReadCloser {
	rest := io.Reader(rc)
	if err != nil {
		rest = errReader{err}
	}
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(b), rest), rc}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func (t *traceTransport) write(e TraceEntry) {
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, _ = t.w.Write(append(line, '\n'))
}
