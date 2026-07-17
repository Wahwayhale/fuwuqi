package api

import (
	"crypto/rand"
	"fmt"
)

func generateID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
