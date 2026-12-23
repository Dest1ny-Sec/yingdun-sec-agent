package core

import (
	"crypto/rand"
	"encoding/hex"
)

// newID returns a random hex identifier without pulling in a uuid
// dependency. 16 random bytes is far more entropy than a run needs.
func newID() string {
	b := make([]byte, 16)
	// crypto/rand.Read never fails on supported platforms; a returned error
	// here would indicate a broken CSPRNG, so panic is the honest response.
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
