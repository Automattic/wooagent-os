// Package httpbody reads HTTP response bodies up to a size limit. Every
// response the daemon reads goes through it. Pass res.Body as the standard
// client returns it, so a compressed response is counted after decompression.
package httpbody

import (
	"errors"
	"io"
)

// ErrTooLarge means a response body was longer than the caller's limit.
var ErrTooLarge = errors.New("response exceeded the size limit")

// Limits, in bytes, for each kind of response.
const (
	StoreMax     = 10 << 20 // a successful store response
	ErrorMax     = 64 << 10 // the body of an error status
	PairingMax   = 64 << 10 // a pairing response
	LLMMax       = 10 << 20 // a successful LLM provider response
	ModelListMax = 4 << 20  // a provider's model listing
)

// Read returns all of r if it holds at most max bytes, and ErrTooLarge
// with no data if it holds more. Use it where a partial body is no good.
func Read(r io.Reader, max int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, max+1))
	if int64(len(raw)) > max {
		return nil, ErrTooLarge
	}
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// ReadTruncated returns at most the first max bytes of r, along with any
// read error. Use it for error bodies, where the start is enough and the
// status still has to be reported.
func ReadTruncated(r io.Reader, max int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, max))
}
