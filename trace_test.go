package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithTraceRedacts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"api_key_secret":"s3cret","token_value":"pve-tok","gcp_credentials":{"private_key":"PEM"},"key":"ziti-key","password_len":12,"force_password_reset":true,"masked_password":"****","name":"keep"}`))
	}))
	defer srv.Close()
	var buf bytes.Buffer
	c, err := New(srv.URL, APIKeyAuth{Key: "k", Secret: "s"}, WithHTTPClient(srv.Client()), WithTrace(&buf))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), Request{Operation: "x", Method: "POST", Path: "/api/x", Body: []byte(`{"password":"hunter2"}`)}); err != nil {
		t.Fatal(err)
	}
	var e TraceEntry
	if err := json.Unmarshal(buf.Bytes(), &e); err != nil {
		t.Fatalf("%v: %s", err, buf.Bytes())
	}
	if e.Method != "POST" || e.Status != 200 || e.Request.Headers["Authorization"] != "[redacted]" {
		t.Errorf("entry = %+v", e)
	}
	s := buf.String()
	for _, secret := range []string{"hunter2", "s3cret", "pve-tok", "PEM", "ziti-key"} {
		if strings.Contains(s, secret) {
			t.Errorf("trace holds %q: %s", secret, s)
		}
	}
	for _, kept := range []string{`"name":"keep"`, `"password_len":12`, `"force_password_reset":true`, `"masked_password":"****"`} {
		if !strings.Contains(e.Response.Body, kept) {
			t.Errorf("response body lacks %s: %s", kept, e.Response.Body)
		}
	}
}

func TestRedactJSONScrubsCopiesOfSecrets(t *testing.T) {
	var v any
	_ = json.Unmarshal([]byte(`{"session_token":"eyJhbGciOi.jwt.sig","connect_url":"/#/connect/login/dash/u1/eyJhbGciOi.jwt.sig","items":[{"note":"token eyJhbGciOi.jwt.sig here"}],"pin":"1234","label":"1234"}`), &v)
	out, _ := json.Marshal(redactJSON(v))
	s := string(out)
	if strings.Contains(s, "eyJhbGciOi") {
		t.Errorf("a copy of the token survived: %s", s)
	}
	if !strings.Contains(s, `"connect_url":"/#/connect/login/dash/u1/[redacted]"`) || !strings.Contains(s, `"label":"1234"`) {
		t.Errorf("redacted too much or too little: %s", s)
	}
}

func TestWithTraceFailsClosed(t *testing.T) {
	replies := map[string]struct{ ct, body string }{
		"/malformed": {"application/json", `{"token":"eyJ.leak","user_id":"u"`},
		"/binary":    {"application/zip", "PK\x03\x04secret-archive"},
		"/html":      {"text/html", "<html>Internal Error</html>"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rep := replies[r.URL.Path]
		w.Header().Set("Content-Type", rep.ct)
		_, _ = w.Write([]byte(rep.body))
	}))
	defer srv.Close()
	var buf bytes.Buffer
	c, err := New(srv.URL, APIKeyAuth{Key: "k", Secret: "s"}, WithHTTPClient(srv.Client()), WithTrace(&buf))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, path := range []string{"/malformed", "/binary", "/html"} {
		_, _ = c.Do(ctx, Request{Operation: "x", Method: "GET", Path: path, Query: map[string][]string{"token": {"q-leak"}, "page": {"2"}}})
	}
	_, _ = c.Do(ctx, Request{Operation: "x", Method: "POST", Path: "/html", Body: []byte("username=u&password=form-leak"), ContentType: "application/x-www-form-urlencoded"})
	s := buf.String()
	for _, secret := range []string{"eyJ.leak", "secret-archive", "q-leak", "form-leak"} {
		if strings.Contains(s, secret) {
			t.Errorf("trace holds %q: %s", secret, s)
		}
	}
	for _, kept := range []string{"Internal Error", "page=2", "token=%5Bredacted%5D", "not valid JSON, not recorded", "[application/zip body, 18 bytes, not recorded]"} {
		if !strings.Contains(s, kept) {
			t.Errorf("trace lacks %q: %s", kept, s)
		}
	}
}

// countingReader yields n bytes of JSON-ish filler and counts what is read.
type countingReader struct{ n, read int }

func (r *countingReader) Read(p []byte) (int, error) {
	if r.read >= r.n {
		return 0, io.EOF
	}
	k := min(len(p), r.n-r.read)
	for i := range p[:k] {
		p[i] = ' '
	}
	r.read += k
	return k, nil
}

func TestWithTraceBoundsWhatItReads(t *testing.T) {
	body := &countingReader{n: 70 << 20}
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(body), Request: req}, nil
	})
	var buf bytes.Buffer
	c, err := New("https://kasm.example.com", APIKeyAuth{Key: "k", Secret: "s"}, WithHTTPClient(&http.Client{Transport: NewTraceTransport(base, &buf)}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Do(context.Background(), Request{Operation: "x", Method: "GET", Path: "/api/x"})
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v", err)
	}
	if body.read > maxResponse+1+traceCaptureLimit {
		t.Errorf("read %d bytes of a %d byte body", body.read, body.n)
	}
	if !strings.Contains(buf.String(), "too large to redact, not recorded") {
		t.Errorf("trace = %s", buf.String())
	}
}

func TestWithTracePassesLargeBodiesThroughWhole(t *testing.T) {
	want := strings.Repeat("x", traceCaptureLimit+10)
	var got string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		got = string(b)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader(want)), Request: req}, nil
	})
	rt := NewTraceTransport(base, io.Discard)
	req, _ := http.NewRequest("POST", "https://kasm.example.com/api/x", strings.NewReader(want))
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if got != want || string(b) != want {
		t.Errorf("request %d bytes, response %d bytes; want %d", len(got), len(b), len(want))
	}
}
