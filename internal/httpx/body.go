package httpx

import (
	"errors"
	"fmt"
	"io"
)

// ErrBodyTooLarge marks a response body over its byte limit. The body is refused, not cut:
// a truncated JSON document or image is a silent corruption.
var ErrBodyTooLarge = errors.New("response body too large")

// ReadAllLimited reads all of r, or fails with ErrBodyTooLarge when r holds more than max bytes.
func ReadAllLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return b, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w: over %d bytes", ErrBodyTooLarge, max)
	}
	return b, nil
}

// CopyLimited copies src to dst, or fails with ErrBodyTooLarge when src holds more than max
// bytes. On that error dst holds a partial copy; the caller must discard it.
func CopyLimited(dst io.Writer, src io.Reader, max int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return fmt.Errorf("%w: over %d bytes", ErrBodyTooLarge, max)
	}
	return nil
}
