package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

func checkCode(offer, answer signal) string {
	b, _ := json.Marshal([]signal{offer, answer})
	h := sha256.Sum256(b)
	return fmt.Sprintf("%X-%X", h[:3], h[3:6])
}
