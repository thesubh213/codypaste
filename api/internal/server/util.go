package server

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
)

// cryptoRandRead reads exactly len(b) bytes from crypto/rand.
func cryptoRandRead(b []byte) (int, error) { return rand.Read(b) }

func randomJTI() string {
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%x", buf[:])
}

func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}
