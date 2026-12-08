package provider

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// endless never runs out and counts what was read from it.
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	e.read += len(p)
	return len(p), nil
}

func TestReadResponseBody(t *testing.T) {
	if b, err := ReadResponseBody(bytes.NewReader([]byte("12345")), 5); err != nil || string(b) != "12345" {
		t.Errorf("a body at the limit: %q, %v", b, err)
	}
	if _, err := ReadResponseBody(bytes.NewReader([]byte("123456")), 5); !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("a body over the limit: %v, want ErrResponseTooLarge", err)
	}
	src := &endless{}
	if _, err := ReadResponseBody(src, 1<<20); !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("an endless body: %v, want ErrResponseTooLarge", err)
	}
	if src.read > 2<<20 {
		t.Errorf("read %d bytes of an endless body with a 1 MiB limit", src.read)
	}
	var _ io.Reader = src
}
