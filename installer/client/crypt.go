package main

// crypted_password for subiquity's /identity.
//
// subiquity's IdentityData carries `crypted_password`, not a plaintext one (see
// subiquity/common/types/__init__.py: IdentityData), so the client hashes the
// password here and the plaintext never leaves this process - it is not sent to
// subiquity, not logged, and not kept after the request. The format is SHA-512
// crypt (crypt(5) "$6$"), the one Ubuntu's own tools produce: `openssl passwd -6`
// on the same salt gives the same string (the test vectors are in crypt_test.go).

import (
	"crypto/rand"
	"crypto/sha512"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const cryptBase64Alphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

const (
	cryptDefaultRounds = 5000
	cryptMinRounds     = 1000
	cryptMaxRounds     = 999999999
	cryptSaltLength    = 16
)

// sha512Crypt hashes password with the SHA-512 crypt scheme (crypt(5)) using
// salt. An empty salt means "generate one". The salt may carry a rounds cost as
// crypt(5) writes it ("rounds=N$salt"), which is honoured; a salt longer than 16
// characters is cut at 16, as every implementation does.
func sha512Crypt(password, salt string) (string, error) {
	rounds := cryptDefaultRounds

	if salt == "" {
		raw := make([]byte, 12)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		salt = cryptBase64(raw, cryptSaltLength)
	}

	salt = strings.TrimPrefix(salt, "$6$")
	if strings.HasPrefix(salt, "rounds=") {
		rest := strings.TrimPrefix(salt, "rounds=")
		digits := rest
		if i := strings.IndexByte(rest, '$'); i >= 0 {
			digits = rest[:i]
			salt = rest[i+1:]
		} else {
			return "", fmt.Errorf("crypt spec %q has rounds= but no salt", rest)
		}
		parsed, err := strconv.Atoi(digits)
		if err != nil {
			return "", fmt.Errorf("invalid rounds %q in crypt spec", digits)
		}
		rounds = parsed
		if rounds < cryptMinRounds {
			rounds = cryptMinRounds
		}
		if rounds > cryptMaxRounds {
			rounds = cryptMaxRounds
		}
	}
	if i := strings.IndexByte(salt, '$'); i >= 0 {
		salt = salt[:i]
	}
	salt = string([]byte(salt)[:min(len(salt), cryptSaltLength)])

	pw := []byte(password)

	// digest B: the password, the salt, the password again.
	b := sha512.New()
	b.Write(pw)
	b.Write([]byte(salt))
	b.Write(pw)
	digestB := b.Sum(nil)

	// digest A: password, salt, then B repeated once per password byte, then the
	// bit-driven alternation over the password length.
	a := sha512.New()
	a.Write(pw)
	a.Write([]byte(salt))
	// B goes in as a total of len(pw) bytes (B is 64 bytes, so for a normal
	// password that is B cut short, not B repeated len(pw) times - the two are
	// different strings and only this one matches OpenSSL).
	for remaining := len(pw); remaining > 0; {
		block := min(len(digestB), remaining)
		a.Write(digestB[:block])
		remaining -= block
	}
	for i := len(pw); i > 0; i >>= 1 {
		if i&1 != 0 {
			a.Write(digestB)
		} else {
			a.Write(pw)
		}
	}
	digestA := a.Sum(nil)

	// Sequence P: the password repeated to the password's own length via a hash.
	dp := sha512.New()
	for i := 0; i < len(pw); i++ {
		dp.Write(pw)
	}
	digestP := dp.Sum(nil)
	p := make([]byte, 0, len(pw))
	for len(p) < len(pw) {
		p = append(p, digestP...)
	}
	p = p[:len(pw)]

	// Sequence S: salt bytes recycled from digestA, to the salt's length.
	ds := sha512.New()
	for i := 0; i < 16+int(digestA[0]); i++ {
		ds.Write([]byte(salt))
	}
	digestS := ds.Sum(nil)
	s := make([]byte, 0, len(salt))
	for len(s) < len(salt) {
		s = append(s, digestS...)
	}
	s = s[:len(salt)]

	// The rounds loop: alternate which of P and the running digest go in first,
	// and drop S every third round and P every seventh.
	c := digestA
	for i := 0; i < rounds; i++ {
		h := sha512.New()
		if i&1 != 0 {
			h.Write(p)
		} else {
			h.Write(c)
		}
		if i%3 != 0 {
			h.Write(s)
		}
		if i%7 != 0 {
			h.Write(p)
		}
		if i&1 != 0 {
			h.Write(c)
		} else {
			h.Write(p)
		}
		c = h.Sum(nil)
	}

	encoded := cryptSha512Encode(c)
	if rounds != cryptDefaultRounds {
		return fmt.Sprintf("$6$rounds=%d$%s$%s", rounds, salt, encoded), nil
	}
	return fmt.Sprintf("$6$%s$%s", salt, encoded), nil
}

// checkCryptPassword verifies a password against a SHA-512 crypt hash. The client
// itself only needs the hash, but a verification path makes sha512Crypt's
// contract testable end to end, and the comparison is constant time because the
// password it guards is not a throwaway.
func checkCryptPassword(password, hash string) error {
	if !strings.HasPrefix(hash, "$6$") {
		return fmt.Errorf("not a SHA-512 crypt hash: %q", hash)
	}
	rest := strings.TrimPrefix(hash, "$6$")
	separator := strings.LastIndexByte(rest, '$')
	if separator < 0 {
		return fmt.Errorf("malformed SHA-512 crypt hash: %q", hash)
	}
	saltSpec := rest[:separator]
	got, err := sha512Crypt(password, saltSpec)
	if err != nil {
		return err
	}
	if len(got) != len(hash) {
		return errors.New("password does not match")
	}
	var difference byte
	for i := 0; i < len(got); i++ {
		difference |= got[i] ^ hash[i]
	}
	if difference != 0 {
		return errors.New("password does not match")
	}
	return nil
}

// cryptSha512Encode is the byte-permutation encoding crypt(5) uses for SHA-512:
// b64_from_24bit over 3-byte groups taken in the documented order.
func cryptSha512Encode(c []byte) string {
	order := [][3]int{
		{0, 21, 42}, {22, 43, 1}, {44, 2, 23}, {3, 24, 45}, {25, 46, 4},
		{47, 5, 26}, {6, 27, 48}, {28, 49, 7}, {50, 8, 29}, {9, 30, 51},
		{31, 52, 10}, {53, 11, 32}, {12, 33, 54}, {34, 55, 13}, {56, 14, 35},
		{15, 36, 57}, {37, 58, 16}, {59, 17, 38}, {18, 39, 60}, {40, 61, 19},
		{62, 20, 41},
	}
	var out strings.Builder
	for _, group := range order {
		word := uint32(c[group[0]])<<16 | uint32(c[group[1]])<<8 | uint32(c[group[2]])
		for i := 0; i < 4; i++ {
			out.WriteByte(cryptBase64Alphabet[word&0x3f])
			word >>= 6
		}
	}
	// The 21 groups cover bytes 0..62 in the documented order and leave the
	// 64th; the last two characters carry it, so the encoding is 86 characters
	// and not 84. Every vector in crypt_test.go fails without this.
	last := uint32(c[63])
	for i := 0; i < 2; i++ {
		out.WriteByte(cryptBase64Alphabet[last&0x3f])
		last >>= 6
	}
	return out.String()
}

// cryptBase64 encodes raw with crypt's alphabet, without padding. crypt's
// alphabet is standard base64 with '.' and '/' swapped relative to MIME, which is
// why there is an explicit table rather than encoding/base64.
func cryptBase64(raw []byte, length int) string {
	var out strings.Builder
	for i := 0; i+2 < len(raw) && out.Len() < length; i += 3 {
		word := uint32(raw[i])<<16 | uint32(raw[i+1])<<8 | uint32(raw[i+2])
		for j := 0; j < 4 && out.Len() < length; j++ {
			out.WriteByte(cryptBase64Alphabet[word&0x3f])
			word >>= 6
		}
	}
	return out.String()
}
