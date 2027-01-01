package ids

import (
	"crypto/rand"
	"encoding/base32"
	"strings"
	"time"
)

var enc = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

// New returns a sortable, URL-safe identifier with a prefix. The format is
// prefix_<timestamp+random>, analogous to ULID.
func New(prefix string) string {
	var buf [16]byte
	now := uint64(time.Now().UnixMilli())
	for i := 0; i < 6; i++ {
		buf[i] = byte(now >> (8 * (5 - i)))
	}
	if _, err := rand.Read(buf[6:]); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	s := enc.EncodeToString(buf[:])
	return prefix + "_" + s
}

func Normalize(s string) string {
	return strings.TrimSpace(s)
}
