package sdk

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileHelpers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "motd.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := FileFromReader(strings.NewReader("hello"), "motd.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []File{f, r, NewFile([]byte("hello"), "motd.txt")} {
		b, err := f.Bytes()
		if err != nil || string(b) != "hello" || f.Filename() != "motd.txt" {
			t.Errorf("file = %q %q %v", b, f.Filename(), err)
		}
	}
	ct, body, err := multipartBody(struct {
		File File   `json:"file"`
		Name string `json:"name"`
	}{f, "m"})
	if err != nil || !strings.HasPrefix(ct, "multipart/form-data") {
		t.Fatal(ct, err)
	}
	var sb strings.Builder
	_, _ = io.Copy(&sb, body)
	if !strings.Contains(sb.String(), `filename="motd.txt"`) || !strings.Contains(sb.String(), "hello") {
		t.Errorf("body: %s", sb.String())
	}
}
