package sdk

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type countingSource struct {
	tokens      []string
	n           int
	invalidated int
}

func (s *countingSource) Token(context.Context) (string, error) { return s.tokens[s.n], nil }

func (s *countingSource) Invalidate() { s.invalidated++; s.n++ }

func TestBearerRefreshesOnceAfter401(t *testing.T) {
	var calls atomic.Int32
	var bodies []string
	c := newTestClientAuth(t, &countingSource{tokens: []string{"old", "new", "newer"}}, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if r.Header.Get("Authorization") != "Bearer new" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	if _, err := c.Do(context.Background(), Request{Operation: "x", Method: "POST", Path: "/api/x", Body: []byte(`{"a":1}`)}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || bodies[1] != `{"a":1}` {
		t.Errorf("calls = %d, bodies = %q", calls.Load(), bodies)
	}
}

func TestStaticBearerIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	c := newTestClientAuth(t, StaticToken("t"), func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	if _, err := c.Do(context.Background(), Request{Operation: "x", Method: "GET", Path: "/api/x"}); err == nil || calls.Load() != 1 {
		t.Fatalf("err = %v, calls = %d", err, calls.Load())
	}
}

func TestPointerBearerRefreshesToo(t *testing.T) {
	var calls atomic.Int32
	src := &countingSource{tokens: []string{"old", "new"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer new" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, &BearerAuth{Source: src}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), Request{Operation: "x", Method: "GET", Path: "/api/x"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || src.invalidated != 1 {
		t.Errorf("calls = %d, invalidated = %d", calls.Load(), src.invalidated)
	}
}
