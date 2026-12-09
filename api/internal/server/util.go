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
	if _, err := rand.Read(buf[:]); err != nil {
		// A failed crypto/rand means identifiers (and user ids derived from
		// them) could collide: refuse to continue, like the CLI's fsutil.
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%x", buf[:])
}

func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}
