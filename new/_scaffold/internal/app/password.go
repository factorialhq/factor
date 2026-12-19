package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// argon2id's cost, RFC 9106's second recommended option at one pass, as golang.org/x/crypto/argon2 suggests: 64 MiB,
// 4 lanes. A hash carries its own parameters, so raising them later still verifies the hashes made before. Whoever does
// should also rehash on a right password: without it older accounts keep the cheaper hash, and a wrong password for one
// answers faster than an unknown email does (dummyHash has the current cost), which gives away that it exists.
const (
	ARGON2_TIME    = 1
	ARGON2_MEMORY  = 64 * 1024 // KiB
	ARGON2_THREADS = 4
	ARGON2_KEY_LEN = 32
	ARGON2_SALT    = 16
)

// ARGON2_WAIT is how long a hash waits for one of argon2Slots before giving up with ErrPasswordBusy
const ARGON2_WAIT = 10 * time.Second

/*
argon2Slots bounds how many argon2id hashes run at once, each holding ARGON2_MEMORY. Every sign-in hashes, an unknown
email or a paused account included, and so does every signup, so without it a burst of requests could take memory
without limit.
*/
var argon2Slots = make(chan struct{}, max(2, runtime.GOMAXPROCS(0)))

// ErrPasswordBusy is a hash that waited ARGON2_WAIT for one of argon2Slots and got none
var ErrPasswordBusy = errors.New("too many passwords being checked at once")

// idKey is argon2.IDKey run in one of argon2Slots, waiting for one at most ARGON2_WAIT, or until ctx is done
func idKey(ctx context.Context, password string, salt []byte, passes uint32, memory uint32, threads uint8, keyLen uint32) ([]byte, error) {
	timer := time.NewTimer(ARGON2_WAIT)
	defer timer.Stop()
	select {
	case argon2Slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrPasswordBusy
	}
	defer func() { <-argon2Slots }()
	return argon2.IDKey([]byte(password), salt, passes, memory, threads, keyLen), nil
}

// errMalformedHash is a stored hash VerifyPassword can't read
var errMalformedHash = errors.New("password hash isn't argon2id in PHC form")

var b64 = base64.RawStdEncoding

// HashPassword is password's argon2id hash with a random salt, in PHC form: $argon2id$v=19$m=…,t=…,p=…$salt$key
func HashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, ARGON2_SALT)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := idKey(ctx, password, salt, ARGON2_TIME, ARGON2_MEMORY, ARGON2_THREADS, ARGON2_KEY_LEN)
	if err != nil {
		return "", err
	}
	return phc(salt, key), nil
}

// phc is salt and key, hashed with the current ARGON2_ parameters, in PHC form
func phc(salt []byte, key []byte) string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, ARGON2_MEMORY, ARGON2_TIME, ARGON2_THREADS,
		b64.EncodeToString(salt), b64.EncodeToString(key))
}

// VerifyPassword is whether password hashes to hash, with hash's own salt and parameters, compared in constant time
func VerifyPassword(ctx context.Context, password string, hash string) (bool, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errMalformedHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errMalformedHash
	}
	var memory, passes uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &passes, &threads); err != nil || passes == 0 || threads == 0 {
		return false, errMalformedHash
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, errMalformedHash
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errMalformedHash
	}
	got, err := idKey(ctx, password, salt, passes, memory, threads, uint32(len(want)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash is a hash no password is checked against for real: sign-in verifies against it when the email has no
// password, so an unknown email takes about as long to refuse as a wrong password. It hashes once, outside argon2Slots
// and with a fixed salt, so it can't fail: a busy first sign-in mustn't leave it broken until restart.
var dummyHash = sync.OnceValue(func() string {
	salt := make([]byte, ARGON2_SALT)
	return phc(salt, argon2.IDKey([]byte("not anyone's password"), salt, ARGON2_TIME, ARGON2_MEMORY, ARGON2_THREADS, ARGON2_KEY_LEN))
})
