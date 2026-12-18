package ledger

import (
	"crypto/rand"
	"encoding/hex"
)

// NewTraceID — короткий идентификатор трассировки без внешней зависимости.
func NewTraceID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "trace-000000000000000000000000"
	}
	return hex.EncodeToString(b[:])
}
