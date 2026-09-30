// jwtkey membuat private key Ed25519 untuk menandatangani access token JWT.
//
//	go run ./cmd/jwtkey                 -> jwt_private.pem
//	go run ./cmd/jwtkey path/ke/key.pem
package main

import (
	"app-kita/internal/authn"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"log"
	"os"
)

func main() {
	path := "jwt_private.pem"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}

	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	data, err := authn.EncodePrivateKeyPEM(key)
	if err != nil {
		log.Fatal(err)
	}

	// O_EXCL: jangan pernah menimpa key yang ada. Key tertimpa = semua access token aktif
	// langsung tidak sah, dan key lama tidak bisa dikembalikan.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		log.Fatalf("Gagal membuat %s: %v (hapus manual dulu kalau memang mau ganti key)", path, err)
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		log.Fatal(err)
	}

	fmt.Printf("Private key tersimpan di %s (kid %s). Jangan di-commit.\n", path, authn.KeyID(pub))
}
