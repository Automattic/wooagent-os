package httpbody

import (
	"errors"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRead_Boundary(t *testing.T) {
	const max = 16

	got, err := Read(strings.NewReader(strings.Repeat("a", max)), max)
	if err != nil || len(got) != max {
		t.Errorf("at the limit: len=%d err=%v, want %d bytes and no error", len(got), err, max)
	}

	got, err = Read(strings.NewReader(strings.Repeat("a", max+1)), max)
	if !errors.Is(err, ErrTooLarge) || got != nil {
		t.Errorf("past the limit: len=%d err=%v, want no data and ErrTooLarge", len(got), err)
	}
}

func TestRead_PassesReadErrorThrough(t *testing.T) {
	boom := errors.New("connection reset")
	if _, err := Read(iotest.ErrReader(boom), 16); err != boom {
		t.Errorf("err=%v, want the reader's own error", err)
	}
}

func TestReadTruncated(t *testing.T) {
	const max = 16

	got, err := ReadTruncated(strings.NewReader(strings.Repeat("a", max*4)), max)
	if err != nil || len(got) != max {
		t.Errorf("len=%d err=%v, want exactly %d bytes and no error", len(got), err, max)
	}
}
