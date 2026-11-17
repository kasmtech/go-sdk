package sdk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestExpandPath(t *testing.T) {
	got, err := ExpandPath("/api/x/{a}/y/{b}", map[string]string{"a": "1 2", "b": "c/d"})
	if err != nil || got != "/api/x/1%202/y/c%2Fd" {
		t.Fatalf("ExpandPath = %q, %v", got, err)
	}
	if _, err := ExpandPath("/api/x/{a}", nil); err == nil {
		t.Fatal("missing value accepted")
	}
}

func TestDo(t *testing.T) {
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, body = r, nil
		body, _ = io.ReadAll(r.Body)
		if r.URL.Path == "/api/fail" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"title":"Insufficient permissions","status":403,"detail":"Unauthorized"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, APIKeyAuth{Key: "k", Secret: "s"}, WithUserAgent("test/1"))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := c.Do(context.Background(), Request{
		Operation: "x.create", Method: "post", Path: "/api/x",
		Query: url.Values{"page": {"2"}}, Body: []byte(`{"a":1}`),
	})
	if err != nil || resp.Status != 200 || string(resp.Body) != `{"ok":true}` {
		t.Fatalf("Do = %+v, %v", resp, err)
	}
	if got.Method != "POST" || got.URL.RawQuery != "page=2" || string(body) != `{"a":1}` ||
		got.Header.Get("Content-Type") != "application/json" || got.Header.Get("User-Agent") != "test/1" ||
		got.Header.Get("Authorization") == "" {
		t.Fatalf("request %s %s %q headers %v", got.Method, got.URL, body, got.Header)
	}

	_, err = c.Do(context.Background(), Request{Operation: "x.fail", Method: "GET", Path: "/api/fail"})
	var de *Error
	if !errors.As(err, &de) || de.Status != 403 || de.Title != "Insufficient permissions" || de.Op != "x.fail" {
		t.Fatalf("error = %#v", err)
	}
}

func TestDoSendsExtraHeadersUnderItsOwn(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, APIKeyAuth{Key: "k", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{"Idempotency-Key": {"abc"}, "Authorization": {"Bearer stolen"}}
	if _, err := c.Do(context.Background(), Request{Operation: "x", Method: "POST", Path: "/api/x", Body: []byte(`{}`), Header: h}); err != nil {
		t.Fatal(err)
	}
	if got.Get("Idempotency-Key") != "abc" || got.Get("Authorization") != "Basic azpz" {
		t.Errorf("headers = %v", got)
	}
}
