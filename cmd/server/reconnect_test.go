package main

import (
	"bytes"
	"encoding/json"
	"kiki-ops/internal/dispatch"
	"testing"
)

func TestReconnectCursor(t *testing.T) {
	var src, dst bytes.Buffer
	s := dispatch.Session{ID: "job"}
	frame := func(f dispatch.Frame) {
		src.Reset()
		if err := json.NewEncoder(&src).Encode(f); err != nil {
			t.Fatal(err)
		}
	}
	frame(dispatch.Frame{ID: s.ID, Data: []byte("한글")})
	src.WriteString("{\"data\":")
	if _, err := readFrames(&src, &dst, &s); err == nil || s.Offset != 6 {
		t.Fatal(err, s)
	}
	for _, f := range []dispatch.Frame{
		{ID: "other", Offset: 6, Data: []byte("wrong")},
		{ID: s.ID, Offset: 0, Data: []byte("duplicate")},
		{ID: s.ID, Offset: 7, Data: []byte("gap")},
	} {
		frame(f)
		if _, err := readFrames(&src, &dst, &s); err == nil || s.Offset != 6 {
			t.Fatal(f)
		}
	}
	frame(dispatch.Frame{ID: s.ID, Offset: 6, Data: []byte(" log")})
	code := 2
	if err := json.NewEncoder(&src).Encode(dispatch.Frame{ID: s.ID, Offset: 10, Exit: &code}); err != nil {
		t.Fatal(err)
	}
	if got, err := readFrames(&src, &dst, &s); err != nil || got != 2 || dst.String() != "한글 log" {
		t.Fatal(got, err, dst.String())
	}
}

func TestRecoveryIdentity(t *testing.T) {
	j := jobRecord{ID: "one"}
	key := executionID(j, 1, "peer", "run")
	for _, v := range []string{executionID(j, 2, "peer", "run"), executionID(j, 1, "peer", "dryrun"), executionID(j, 1, "other", "run")} {
		if key == v {
			t.Fatal("shared execution key")
		}
	}
}

func TestInterruptedFrame(t *testing.T) {
	s := dispatch.Session{ID: "job"}
	var src, dst bytes.Buffer
	f := dispatch.Frame{ID: s.ID, Interrupted: true}
	if err := json.NewEncoder(&src).Encode(f); err != nil {
		t.Fatal(err)
	}
	if code, err := readFrames(&src, &dst, &s); err != nil || code != runnerInterrupted {
		t.Fatal(code, err)
	}
	zero := 0
	f.Exit = &zero
	if err := json.NewEncoder(&src).Encode(f); err != nil {
		t.Fatal(err)
	}
	if _, err := readFrames(&src, &dst, &s); err == nil {
		t.Fatal("conflicting terminal state")
	}
}
