package rpc

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// NDJSON 帧读取与上限（SPEC §6.1）。
func TestFrameReader_Limits(t *testing.T) {
	const max = 8
	r := newFrameReader(strings.NewReader("12345678\n\nabc\n123456789\n"), max)
	for _, want := range []string{"12345678", "", "abc"} {
		got, err := r.next()
		if err != nil || string(got) != want {
			t.Fatalf("got %q %v, want %q", got, err, want)
		}
	}
	if _, err := r.next(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("9 bytes: %v", err)
	}
	// 大于缓冲区的行。
	big := newFrameReader(strings.NewReader(strings.Repeat("a", 200<<10)+"\n"), 100<<10)
	if _, err := big.next(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("big: %v", err)
	}
	ok := newFrameReader(strings.NewReader(strings.Repeat("a", 100<<10)+"\n"), 100<<10)
	if got, err := ok.next(); err != nil || len(got) != 100<<10 {
		t.Fatalf("exact: %d %v", len(got), err)
	}
	// 行中途断开。
	half := newFrameReader(strings.NewReader(`{"v":1`), max*10)
	if _, err := half.next(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("half: %v", err)
	}
	eof := newFrameReader(strings.NewReader(""), max)
	if _, err := eof.next(); !errors.Is(err, io.EOF) {
		t.Fatalf("eof: %v", err)
	}
}

func TestEncodeFrame_Limit(t *testing.T) {
	b, err := encodeFrame(map[string]string{"a": "b"}, 9)
	if err != nil || string(b) != "{\"a\":\"b\"}\n" {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := encodeFrame(map[string]string{"a": "bc"}, 9); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("over: %v", err)
	}
}
