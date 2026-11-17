package sdk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Request is one API call described by its operation rather than by a typed
// method: what a spec-driven consumer (kcli's generic commands, kMCP) builds
// from the OpenAPI document. Path must already have its path parameters
// substituted and escaped (see ExpandPath).
type Request struct {
	Operation   string // operationId, used in errors
	Method      string
	Path        string
	Query       url.Values
	Body        []byte
	ContentType string
	// Header are extra request headers (Idempotency-Key, say). The client's
	// own, authentication included, are set over them.
	Header http.Header
}

// Response is a successful (2xx) reply.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
}

// maxResponse bounds a response body read into memory.
const maxResponse = 64 << 20

// Do sends req with the client's authentication and returns the reply. A
// non-2xx status is returned as an *Error, classified exactly as the typed
// methods classify theirs, and a failure to reach the server as a
// *ConnectionError. Do resends once with a fresh token from a
// RefreshingTokenSource after a 401, and, with WithRetries, a GET, PUT or
// DELETE refused with 429 or 503, as the typed methods do; it does not
// retry anything else.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	u := c.t.base + req.Path
	if len(req.Query) > 0 {
		u += "?" + req.Query.Encode()
	}
	var body io.Reader
	if req.Body != nil {
		body = bytes.NewReader(req.Body)
	}
	hr, err := http.NewRequestWithContext(ctx, strings.ToUpper(req.Method), u, body)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", req.Operation, err)
	}
	for k, vs := range req.Header {
		for _, v := range vs {
			hr.Header.Add(k, v)
		}
	}
	if req.Body != nil {
		ct := req.ContentType
		if ct == "" {
			ct = "application/json"
		}
		hr.Header.Set("Content-Type", ct)
	}
	if err := c.t.editor(ctx, hr); err != nil {
		return nil, fmt.Errorf("%s: %w", req.Operation, err)
	}
	resp, err := c.t.http.Do(hr)
	if err != nil {
		return nil, sendError(req.Operation, err)
	}
	defer resp.Body.Close()
	data, err := readReply(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, replyError(req.Operation, resp, data, err)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: reading the reply: %w", req.Operation, err)
	}
	return &Response{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Body: data}, nil
}

// readReply reads a reply body, up to maxResponse bytes. When the body
// cannot be read in full (the connection dropped, or it is larger), it
// returns what it read along with the error, so the caller can still report
// the status that did arrive.
func readReply(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxResponse+1))
	if err == nil && len(b) > maxResponse {
		return b[:maxResponse], fmt.Errorf("reply larger than %d bytes", maxResponse)
	}
	return b, err
}

// replyError is the *Error for a non-2xx reply. The status is known once
// the headers have arrived, so a body that could not be read in full
// (readErr) still gives an *Error, with the failure in its detail.
func replyError(op string, resp *http.Response, body []byte, readErr error) *Error {
	e := errorFrom(op, resp, body)
	if readErr != nil {
		e.Detail = strings.TrimSpace(e.Detail + " (the reply body could not be read in full: " + readErr.Error() + ")")
	}
	return e
}

// ExpandPath substitutes {name} placeholders in an OpenAPI path template,
// escaping each value as one path segment. Every placeholder must have a value.
func ExpandPath(template string, values map[string]string) (string, error) {
	var b strings.Builder
	rest := template
	for {
		i := strings.IndexByte(rest, '{')
		if i < 0 {
			b.WriteString(rest)
			return b.String(), nil
		}
		j := strings.IndexByte(rest[i:], '}')
		if j < 0 {
			return "", fmt.Errorf("path %q: unclosed placeholder", template)
		}
		name := rest[i+1 : i+j]
		v, ok := values[name]
		if !ok || v == "" {
			return "", fmt.Errorf("path %q: no value for {%s}", template, name)
		}
		b.WriteString(rest[:i])
		b.WriteString(url.PathEscape(v))
		rest = rest[i+j+1:]
	}
}
