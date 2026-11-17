package profile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFileStore(t *testing.T) {
	f := &fileStore{path: filepath.Join(t.TempDir(), "credentials.toml")}
	if _, err := f.Get("default", SecretAPIKeySecret); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("expected not found, got %v", err)
	}
	if err := f.Set("default", SecretAPIKeySecret, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if err := f.Set("staging", SecretAPIKeySecret, "other"); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(f.path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("perm = %o", st.Mode().Perm())
	}
	v, err := f.Get("default", SecretAPIKeySecret)
	if err != nil || v != "s3cret" {
		t.Errorf("get = %q, %v", v, err)
	}
	if err := f.Delete("default", SecretAPIKeySecret); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get("default", SecretAPIKeySecret); !errors.Is(err, ErrNoSecret) {
		t.Errorf("expected not found after delete, got %v", err)
	}
	if v, _ := f.Get("staging", SecretAPIKeySecret); v != "other" {
		t.Errorf("other profile disturbed: %q", v)
	}
}

type failingStore struct{}

func (failingStore) Name() string                       { return "failing" }
func (failingStore) Get(string, string) (string, error) { return "", errors.New("no dbus") }
func (failingStore) Set(string, string, string) error   { return errors.New("no dbus") }
func (failingStore) Delete(string, string) error        { return errors.New("no dbus") }

func TestAutoFallsBackAndWarnsOnce(t *testing.T) {
	var warn bytesWriter
	a := &autoStore{primary: failingStore{}, fallback: &fileStore{path: filepath.Join(t.TempDir(), "c.toml")}, warn: &warn}
	if err := a.Set("p", "k", "v"); err != nil {
		t.Fatal(err)
	}
	v, err := a.Get("p", "k")
	if err != nil || v != "v" {
		t.Fatalf("get = %q, %v", v, err)
	}
	if n := warn.count; n != 1 {
		t.Errorf("warned %d times, want 1", n)
	}
}

type bytesWriter struct{ count int }

func (b *bytesWriter) Write(p []byte) (int, error) { b.count++; return len(p), nil }
