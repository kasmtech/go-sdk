package sdk

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"
)

// File is a file sent in a multipart request: build one with NewFile,
// ReadFile or FileFromReader (files.go).
type File = openapi_types.File

// The generated methods (services.gen.go) send through the generated
// client, read the reply with send, and return it through result or value.

// send reads the reply to a generated client call. A failure to send is a
// *ConnectionError, and a non-2xx status is an *Error built from the raw
// body, before anything is decoded, so a malformed, truncated or oversized
// error body still has its status. Only a 2xx reply is decoded, by parse.
func send[R any](op string, rsp *http.Response, err error, parse func(*http.Response) (*R, error)) (*R, error) {
	if err != nil {
		return nil, sendError(op, err)
	}
	defer rsp.Body.Close()
	body, readErr := readReply(rsp.Body)
	if rsp.StatusCode < 200 || rsp.StatusCode >= 300 {
		e := replyError(op, rsp, body, readErr)
		if readErr == nil && e.Problem == nil {
			rsp.Body = io.NopCloser(bytes.NewReader(body))
			if r, err := parse(rsp); err == nil {
				e.Problem = declaredProblem(r, rsp.StatusCode)
			}
		}
		return nil, e
	}
	if readErr != nil {
		return nil, fmt.Errorf("%s: reading the reply: %w", op, readErr)
	}
	rsp.Body = io.NopCloser(bytes.NewReader(body))
	r, err := parse(rsp)
	if err != nil {
		return nil, fmt.Errorf("%s: HTTP %d reply does not decode as the spec declares: %w", op, rsp.StatusCode, err)
	}
	return r, nil
}

// declaredProblem is the error body the operation's spec declares for
// status, as the generated parser decoded it, when that schema is a named
// model that adds fields to a plain problem (ImportProblemDetail). Nil for
// ProblemDetail and HTTPValidationError, whose fields the *Error already
// carries; for an inline schema, whose text is the *Error's detail; and for
// a union of problem types, which errorFrom has already resolved by type.
func declaredProblem(parsed any, status int) any {
	v := reflect.ValueOf(parsed)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return nil
	}
	for _, name := range []string{fmt.Sprintf("ApplicationproblemJSON%d", status), fmt.Sprintf("JSON%d", status)} {
		f := v.Elem().FieldByName(name)
		if !f.IsValid() || f.Kind() != reflect.Pointer || f.IsNil() {
			continue
		}
		switch f.Interface().(type) {
		case *ProblemDetail, *HTTPValidationError:
			return nil
		}
		t := f.Type().Elem()
		if t.Name() == "" || t.Kind() != reflect.Struct {
			return nil
		}
		for i := range t.NumField() {
			if !t.Field(i).IsExported() {
				return nil
			}
		}
		return f.Interface()
	}
	return nil
}

// result returns the decoded success body. A 2xx reply that is not the
// JSON the spec declares (another content type, or null) is an error, never
// a nil or zero result.
func result[T any](op string, resp *http.Response, body []byte, v *T) (*T, error) {
	if v == nil {
		return nil, fmt.Errorf("%s: HTTP %d reply is not the JSON the spec declares (Content-Type %q)",
			op, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if bytes.Equal(bytes.TrimSpace(body), []byte("null")) {
		return nil, fmt.Errorf("%s: HTTP %d reply is null, where the spec declares a value", op, resp.StatusCode)
	}
	return v, nil
}

// value is result for a slice or map reply, which is returned as is.
func value[T any](v *T, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	return *v, nil
}

// checkBody refuses a JSON request body that would send null where the
// spec allows none: a nil slice or map in a required field (one without
// omitempty), at any depth. Go's types already keep null out of every other
// non-nullable field; a nullable one is a Nullable, which is never checked.
func checkBody(op string, v any) error {
	if path := nilRequired(reflect.ValueOf(v), "body"); path != "" {
		return fmt.Errorf("%s: %s is required and cannot be null; use an empty value", op, path)
	}
	return nil
}

func nilRequired(v reflect.Value, path string) string {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return ""
		}
		return nilRequired(v.Elem(), path)
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			fv := v.Field(i)
			if isNullable(fv) {
				continue
			}
			optional := strings.Contains(","+opts+",", ",omitempty,")
			if !optional && (fv.Kind() == reflect.Slice || fv.Kind() == reflect.Map) && fv.IsNil() {
				return path + "." + name
			}
			if p := nilRequired(fv, path+"."+name); p != "" {
				return p
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if p := nilRequired(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); p != "" {
				return p
			}
		}
	case reflect.Map:
		if isNullable(v) {
			return ""
		}
		iter := v.MapRange()
		for iter.Next() {
			if p := nilRequired(iter.Value(), fmt.Sprintf("%s.%v", path, iter.Key())); p != "" {
				return p
			}
		}
	}
	return ""
}

// lastPage reports whether a page of a paged list is its last. Pages are
// numbered from 0.
func lastPage(n, page, size, total int) bool {
	return n == 0 || size <= 0 || (page+1)*size >= total
}

func encodeError(op string, err error) error {
	return fmt.Errorf("%s: encoding the request: %w", op, err)
}

// multipartBody encodes a generated multipart body type as
// multipart/form-data: a File field as a file part, every other set field
// as a form value named by its JSON tag. Unset fields (a nil pointer, an
// unset Nullable) are left out. A form has no null, so a Nullable set to
// null is an error rather than silently dropped.
func multipartBody(v any) (contentType string, body io.Reader, err error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	for i := range rt.NumField() {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fv := rv.Field(i)
		switch {
		case fv.Kind() == reflect.Pointer:
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
		case isNullable(fv):
			if fv.Len() == 0 {
				continue
			}
			v := fv.MapIndex(reflect.ValueOf(true))
			if !v.IsValid() {
				return "", nil, fmt.Errorf("%s: a multipart form cannot send null; leave the field unset", name)
			}
			fv = v
		}
		if f, ok := fv.Interface().(File); ok {
			data, err := f.Bytes()
			if err != nil {
				return "", nil, fmt.Errorf("%s: %w", name, err)
			}
			filename := f.Filename()
			if filename == "" {
				filename = name
			}
			part, err := w.CreateFormFile(name, filename)
			if err != nil {
				return "", nil, err
			}
			if _, err := part.Write(data); err != nil {
				return "", nil, err
			}
			continue
		}
		s, err := formValue(fv)
		if err != nil {
			return "", nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := w.WriteField(name, s); err != nil {
			return "", nil, err
		}
	}
	if err := w.Close(); err != nil {
		return "", nil, err
	}
	return w.FormDataContentType(), &buf, nil
}

// isNullable reports whether v is a Nullable, which is a map[bool]T.
func isNullable(v reflect.Value) bool {
	return v.Kind() == reflect.Map && v.Type().Key().Kind() == reflect.Bool
}

func formValue(v reflect.Value) (string, error) {
	if m, ok := v.Interface().(encoding.TextMarshaler); ok {
		b, err := m.MarshalText()
		return string(b), err
	}
	switch v.Kind() {
	case reflect.String:
		return v.String(), nil
	case reflect.Bool:
		return strconv.FormatBool(v.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'f', -1, 64), nil
	}
	b, err := json.Marshal(v.Interface())
	return string(b), err
}
