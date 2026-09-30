package authn

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
)

// JWKS adalah daftar public key untuk /.well-known/jwks.json (RFC 7517). Service lain
// mengambil key dari sini untuk memverifikasi access token tanpa memegang private key.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// JWK untuk key Ed25519 (tipe OKP, RFC 8037).
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
}

func publicJWK(pub ed25519.PublicKey) JWK {
	return JWK{
		Kty: "OKP",
		Crv: "Ed25519",
		X:   base64.RawURLEncoding.EncodeToString(pub),
		Kid: KeyID(pub),
		Use: "sig",
		Alg: "EdDSA",
	}
}

// KeyID adalah JWK thumbprint (RFC 7638) dari public key, dipakai sebagai "kid". Deterministik:
// semua instance yang memegang key yang sama menghasilkan kid yang sama, dan saat key dirotasi
// kid-nya otomatis berbeda.
func KeyID(pub ed25519.PublicKey) string {
	// Anggota wajib OKP, urut leksikografis, tanpa spasi (RFC 7638 §3.2, RFC 8037 §2).
	canonical := `{"crv":"Ed25519","kty":"OKP","x":"` + base64.RawURLEncoding.EncodeToString(pub) + `"}`
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ParsePrivateKeyPEM membaca private key Ed25519 berformat PKCS#8 PEM ("PRIVATE KEY"),
// format yang dihasilkan cmd/jwtkey dan `openssl genpkey -algorithm ed25519`.
func ParsePrivateKeyPEM(data []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New(`bukan PEM PKCS#8 ("-----BEGIN PRIVATE KEY-----")`)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	ed, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("key bertipe %T, harus Ed25519", key)
	}
	return ed, nil
}

// EncodePrivateKeyPEM kebalikan dari ParsePrivateKeyPEM.
func EncodePrivateKeyPEM(key ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}
