package httpx

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// A body at the limit passes whole; one byte over is refused, never cut. A cut JSON document or
// image would be a silent corruption downstream.
func TestReadAllLimitedRefusesOverLimitAndKeepsExactLimit(t *testing.T) {
	if b, err := ReadAllLimited(strings.NewReader("abcd"), 4); err != nil || string(b) != "abcd" {
		t.Fatalf("at limit: %q, %v", b, err)
	}
	if _, err := ReadAllLimited(strings.NewReader("abcde"), 4); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("over limit: err = %v, want ErrBodyTooLarge", err)
	}
}

func TestCopyLimitedRefusesOverLimitAndKeepsExactLimit(t *testing.T) {
	var dst bytes.Buffer
	if err := CopyLimited(&dst, strings.NewReader("abcd"), 4); err != nil || dst.String() != "abcd" {
		t.Fatalf("at limit: %q, %v", dst.String(), err)
	}
	if err := CopyLimited(&bytes.Buffer{}, strings.NewReader("abcde"), 4); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("over limit: err = %v, want ErrBodyTooLarge", err)
	}
}
