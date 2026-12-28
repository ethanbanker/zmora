// Command serve runs the stand-in for Apple, Discord and Google, for trying the
// sign-in pages in a browser: serve ADDRESS KEYFILE. It writes the private key
// Apple would have given into KEYFILE. GET /<kind>/is says who signs in next.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log"
	"net/http"
	"os"

	"zmora/internal/sso/mock"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("serve ADDRESS KEYFILE")
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[2], pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		log.Fatal(err)
	}
	s := mock.New("zmora-client", "the-secret")
	s.Base, s.AppleKey = "http://"+os.Args[1], &k.PublicKey
	log.Fatal(http.ListenAndServe(os.Args[1], s))
}
