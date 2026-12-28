// Package ids creates public identifiers such as "pay_01jh3k...".
//
// An ID is a short type prefix plus 26 lowercase Crockford base32 characters encoding
// 48 bits of Unix milliseconds and 80 random bits. The time prefix keeps new rows close
// together in B-tree indexes; the prefix tells a human (and a log search) what the ID is.
package ids

import (
	"crypto/rand"
	"encoding/binary"
	"regexp"
	"time"
)

const alphabet = "0123456789abcdefghjkmnpqrstvwxyz"

var (
	prefixRe = regexp.MustCompile(`^[a-z]{2,8}$`)
	idRe     = regexp.MustCompile(`^([a-z]{2,8})_([0-9a-hjkmnp-tv-z]{26})$`)
)

// New returns a new ID with the given prefix. It panics if the prefix is not 2–8 lowercase
// letters, because a bad prefix is a programming error, not a runtime condition.
func New(prefix string) string {
	return newAt(prefix, time.Now())
}

func newAt(prefix string, t time.Time) string {
	if !prefixRe.MatchString(prefix) {
		panic("ids: invalid prefix " + prefix)
	}
	var b [16]byte
	ms := uint64(t.UnixMilli())
	b[0], b[1], b[2] = byte(ms>>40), byte(ms>>32), byte(ms>>24)
	b[3], b[4], b[5] = byte(ms>>16), byte(ms>>8), byte(ms)
	if _, err := rand.Read(b[6:]); err != nil {
		panic("ids: no randomness: " + err.Error())
	}
	return prefix + "_" + encode(b)
}

func encode(b [16]byte) string {
	hi := binary.BigEndian.Uint64(b[:8])
	lo := binary.BigEndian.Uint64(b[8:])
	var out [26]byte
	for i := 25; i >= 0; i-- {
		out[i] = alphabet[lo&31]
		lo = (lo >> 5) | (hi << 59)
		hi >>= 5
	}
	return string(out[:])
}

// Valid reports whether id is well formed and has the wanted prefix.
func Valid(prefix, id string) bool {
	m := idRe.FindStringSubmatch(id)
	return m != nil && m[1] == prefix
}
