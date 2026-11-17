package sdk

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The multipart operations take a File. A File holds its content in
// memory, as the whole request body does, so a request refused with a 401
// or a 429/503 (WithRetries) can be sent again.

// NewFile is a File of data, sent with filename.
func NewFile(data []byte, filename string) File {
	var f File
	f.InitFromBytes(data, filename)
	return f
}

// ReadFile is the file at path, sent with its base name.
func ReadFile(path string) (File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, err
	}
	return NewFile(data, filepath.Base(path)), nil
}

// FileFromReader reads r to its end into a File sent with filename.
func FileFromReader(r io.Reader, filename string) (File, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return File{}, fmt.Errorf("reading %s: %w", filename, err)
	}
	return NewFile(data, filename), nil
}
