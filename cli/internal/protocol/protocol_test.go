package protocol

import (
	"bytes"
	"testing"
)

func TestVarUintRoundTrip(t *testing.T) {
	for _, n := range []uint64{0, 1, 127, 128, 255, 256, 1 << 20, 1 << 40} {
		buf := &bytes.Buffer{}
		WriteVarUint(buf, n)
		got, err := ReadVarUint(newReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if got != n {
			t.Fatalf("n=%d -> %d", n, got)
		}
	}
}

func TestSyncFraming(t *testing.T) {
	payload := []byte("state-vector-bytes")
	frame := EncodeSync(SyncStep1, payload)
	mt, rest, err := DecodeMessage(frame)
	if err != nil {
		t.Fatal(err)
	}
	if mt != MsgSync {
		t.Fatalf("type = %d", mt)
	}
	sub, body, err := DecodeSync(rest)
	if err != nil {
		t.Fatal(err)
	}
	if sub != SyncStep1 || string(body) != string(payload) {
		t.Fatalf("sub=%d body=%q", sub, body)
	}
}

func TestJSONFraming(t *testing.T) {
	msg := ChatMessage{From: "ayesha", Body: "hello", Kind: "chat"}
	frame, err := EncodeJSON(MsgChat, msg)
	if err != nil {
		t.Fatal(err)
	}
	mt, payload, err := DecodeMessage(frame)
	if err != nil || mt != MsgChat {
		t.Fatalf("type=%d err=%v", mt, err)
	}
	var got ChatMessage
	if err := DecodeJSON(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Body != msg.Body || got.From != msg.From {
		t.Fatalf("got %+v", got)
	}
}

func TestAwarenessRoundTrip(t *testing.T) {
	entries := []AwarenessEntry{
		{ClientID: 42, Clock: 7, State: []byte(`{"user":{"id":"a","name":"Ayesha","kind":"browser"}}`)},
		{ClientID: 43, Clock: 1, State: []byte(`{"user":{"id":"b","name":"Ravi","kind":"cli"}}`)},
	}
	got, err := DecodeAwareness(EncodeAwareness(entries))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ClientID != 42 || got[1].Clock != 1 {
		t.Fatalf("decoded %+v", got)
	}
	if string(got[1].State) != string(entries[1].State) {
		t.Fatal("state mismatch")
	}
}

func TestMalformedFramesRejected(t *testing.T) {
	if _, _, err := DecodeMessage([]byte{}); err == nil {
		t.Fatal("expected empty frame to fail")
	}
	if _, _, err := DecodeMessage([]byte{99}); err == nil {
		t.Fatal("expected unknown type to fail")
	}
	// Truncated varuint.
	if _, err := ReadVarUint(newReader([]byte{0x80})); err == nil {
		t.Fatal("expected truncated varuint to fail")
	}
	// Absurd length prefix.
	if _, err := ReadVarBytes(newReader([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F})); err == nil {
		t.Fatal("expected oversized length to fail")
	}
}
