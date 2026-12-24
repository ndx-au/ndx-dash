package auth

import (
	"crypto/ed25519"
	"testing"
)

func TestRequest(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	b := []byte("GET /v2/capabilities")
	sig, e := Sign(key, b)
	if e != nil || !Verify(pub, b, sig) || Verify(pub, []byte("POST"), sig) {
		t.Fatal(e)
	}
	a, c := Token(), Token()
	if !Equal(a, a) || Equal(a, c) || Equal("", "") {
		t.Fatal()
	}
}
