package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
)

func Sign(key ed25519.PrivateKey, request []byte) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid signing key")
	}
	return ed25519.Sign(key, request), nil
}
func Verify(key ed25519.PublicKey, request, sig []byte) bool {
	return len(key) == ed25519.PublicKeySize && ed25519.Verify(key, request, sig)
}
func Token() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func Equal(a, b string) bool {
	return len(a) == 43 && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
