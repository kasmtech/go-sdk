package sdk

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
)

func TestStatusSentinels(t *testing.T) {
	for status, want := range map[int]error{
		400: ErrBadRequest, 401: ErrUnauthenticated, 403: ErrForbidden, 404: ErrNotFound,
		409: ErrConflict, 413: ErrPayloadTooLarge, 422: ErrValidation, 429: ErrRateLimited,
		500: ErrServer, 503: ErrServer,
	} {
		err := error(&Error{Op: "x", Status: status})
		if !errors.Is(err, want) {
			t.Errorf("%d is not %v", status, want)
		}
		if status != http.StatusNotFound && errors.Is(err, ErrNotFound) {
			t.Errorf("%d matched ErrNotFound", status)
		}
	}
	if errors.Is(&Error{Status: 418}, ErrServer) {
		t.Error("418 matched ErrServer")
	}
}

func TestTypedProblem(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"type":"no-resources","title":"No resources","status":503,"detail":"no agent has room","reason":"memory"}`))
	})
	_, err := c.Do(context.Background(), Request{Operation: "session.launch", Method: "POST", Path: "/api/session"})
	var de *Error
	if !errors.As(err, &de) || !errors.Is(err, ErrServer) || de.Type != "no-resources" {
		t.Fatalf("err = %#v", err)
	}
	p, ok := de.Problem.(*NoResourcesProblem)
	if reason, err := p.Reason.Get(); !ok || err != nil || reason != "memory" {
		t.Errorf("problem = %#v", de.Problem)
	}
}

func TestPlainProblemHasNoTypedBody(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"type":"about:blank","title":"Not Found","status":404,"detail":"no zone"}`))
	})
	_, err := c.Do(context.Background(), Request{Operation: "x", Method: "GET", Path: "/api/x"})
	var de *Error
	if !errors.As(err, &de) || !errors.Is(err, ErrNotFound) || de.Problem != nil {
		t.Fatalf("err = %#v", err)
	}
}

func TestConnectionError(t *testing.T) {
	c, err := New("http://127.0.0.1:9", APIKeyAuth{Key: "k", Secret: "s"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Do(context.Background(), Request{Operation: "x", Method: "GET", Path: "/api/x"})
	var ce *ConnectionError
	var oe *net.OpError
	var de *Error
	if !errors.As(err, &ce) || ce.Op != "x" || !errors.As(err, &oe) || errors.As(err, &de) {
		t.Fatalf("err = %#v", err)
	}
}
