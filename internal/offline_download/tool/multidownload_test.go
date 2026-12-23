package tool

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseContentRangeTotal(t *testing.T) {
	cases := map[string]int64{
		"bytes 0-0/12345": 12345,
		"bytes 0-99/100":  100,
		"bytes */0":       0,
		"bytes 0-0/*":     -1,
		"":                -1,
		"garbage":         -1,
	}
	for in, want := range cases {
		if got := ParseContentRangeTotal(in); got != want {
			t.Errorf("ParseContentRangeTotal(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestProbeRangeSupport(t *testing.T) {
	data := []byte("0123456789")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "f.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	if !ProbeRangeSupport(context.Background(), srv.URL, int64(len(data))) {
		t.Error("expected range support for ServeContent server")
	}
	if ProbeRangeSupport(context.Background(), srv.URL, int64(len(data))+1) {
		t.Error("expected probe to fail on size mismatch")
	}

	noRange := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(data)
	}))
	defer noRange.Close()
	if ProbeRangeSupport(context.Background(), noRange.URL, int64(len(data))) {
		t.Error("expected probe to fail when Range is ignored")
	}
}
