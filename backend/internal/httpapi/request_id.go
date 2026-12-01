package httpapi

import "crypto/rand"

func requestID(value string) string {
	if value != "" {
		if canonical, ok := parseUUID(value); ok {
			return canonical
		}
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return formatUUID(id[:])
}
