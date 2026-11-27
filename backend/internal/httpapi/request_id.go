package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

func requestID(value string) string {
	value = strings.TrimPrefix(value, "urn:uuid:")
	value = strings.Trim(value, "{}")
	value = strings.ReplaceAll(value, "-", "")
	id, err := hex.DecodeString(value)
	if err != nil || len(id) != 16 {
		id = make([]byte, 16)
		rand.Read(id[:])
		id[6] = id[6]&0x0f | 0x40
		id[8] = id[8]&0x3f | 0x80
	}
	s := hex.EncodeToString(id[:])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}
