package authn

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var (
	ctx       = context.Background()
	issuedAt  = time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)
	principal = Principal{UserID: "user-1", SessionID: "sess-1", DeviceID: "dev-1"}
)

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func testOptions(now time.Time) Options {
	return Options{Issuer: "app-kita-api", Audience: "app-kita", Now: func() time.Time { return now }}
}

func issue(t *testing.T, s *Signer, p Principal) string {
	t.Helper()
	token, _, err := s.Issue(p, issuedAt)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestIssueAndVerify(t *testing.T) {
	signer := NewSigner(newKey(t), testOptions(issuedAt))
	token, expiresAt, err := signer.Issue(principal, issuedAt)
	if err != nil {
		t.Fatal(err)
	}
	if want := issuedAt.Add(15 * time.Minute); !expiresAt.Equal(want) {
		t.Errorf("expiresAt = %v, mau %v", expiresAt, want)
	}

	got, err := signer.Verifier().Verify(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if got != principal {
		t.Errorf("principal = %+v, mau %+v", got, principal)
	}

	header, _, _ := strings.Cut(token, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(header)
	for _, want := range []string{`"alg":"EdDSA"`, `"typ":"at+jwt"`, `"kid":"` + signer.kid + `"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("header %s tidak berisi %s", raw, want)
		}
	}
}

func TestVerify_Expiry(t *testing.T) {
	signer := NewSigner(newKey(t), testOptions(issuedAt))
	token := issue(t, signer, principal)

	// Masih dalam leeway 30 detik setelah exp.
	inLeeway := NewVerifier(signer.PublicKeys(), testOptions(issuedAt.Add(15*time.Minute+20*time.Second)))
	if _, err := inLeeway.Verify(ctx, token); err != nil {
		t.Errorf("dalam leeway: %v", err)
	}

	expired := NewVerifier(signer.PublicKeys(), testOptions(issuedAt.Add(16*time.Minute)))
	if _, err := expired.Verify(ctx, token); !errors.Is(err, ErrTokenExpired) {
		t.Errorf("err = %v, mau ErrTokenExpired", err)
	}
}

func TestVerify_ForgedExpiredTokenIsInvalidNotExpired(t *testing.T) {
	signer := NewSigner(newKey(t), testOptions(issuedAt))
	attacker := NewSigner(newKey(t), testOptions(issuedAt))
	attacker.kid = signer.kid // pura-pura memakai key kita

	v := NewVerifier(signer.PublicKeys(), testOptions(issuedAt.Add(time.Hour)))
	if _, err := v.Verify(ctx, issue(t, attacker, principal)); !errors.Is(err, ErrTokenInvalid) {
		t.Errorf("err = %v, mau ErrTokenInvalid", err)
	}
}

func TestVerify_Rejects(t *testing.T) {
	key := newKey(t)
	signer := NewSigner(key, testOptions(issuedAt))
	valid := issue(t, signer, principal)
	parts := strings.Split(valid, ".")

	claims := accessClaims{
		SessionID: principal.SessionID,
		DeviceID:  principal.DeviceID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "app-kita-api",
			Subject:   principal.UserID,
			Audience:  jwt.ClaimStrings{"app-kita"},
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(issuedAt.Add(15 * time.Minute)),
		},
	}
	withHeader := func(method jwt.SigningMethod, typ string) *jwt.Token {
		tok := jwt.NewWithClaims(method, claims)
		tok.Header["kid"] = signer.kid
		tok.Header["typ"] = typ
		return tok
	}

	algNone, _ := withHeader(jwt.SigningMethodNone, accessTokenType).SignedString(jwt.UnsafeAllowNoneSignatureType)
	// Serangan klasik "algorithm confusion": HS256 dengan public key sebagai secret.
	hsConfusion, _ := withHeader(jwt.SigningMethodHS256, accessTokenType).SignedString([]byte(key.Public().(ed25519.PublicKey)))
	wrongTyp, _ := withHeader(jwt.SigningMethodEdDSA, "JWT").SignedString(key)

	otherKey := issue(t, NewSigner(newKey(t), testOptions(issuedAt)), principal)
	otherAudience := issue(t, NewSigner(key, Options{Issuer: "app-kita-api", Audience: "service-lain"}), principal)
	otherIssuer := issue(t, NewSigner(key, Options{Issuer: "penerbit-lain", Audience: "app-kita"}), principal)
	noSession := issue(t, signer, Principal{UserID: "user-1", DeviceID: "dev-1"})

	// Ganti satu karakter payload: tanda tangan tidak lagi cocok.
	payload := []byte(parts[1])
	payload[10] ^= 1
	tampered := parts[0] + "." + string(payload) + "." + parts[2]

	cases := map[string]string{
		"alg none":               algNone,
		"HS256 pakai public key": hsConfusion,
		"typ bukan at+jwt":       wrongTyp,
		"key lain (kid lain)":    otherKey,
		"audience lain":          otherAudience,
		"issuer lain":            otherIssuer,
		"tanpa sid":              noSession,
		"payload diubah":         tampered,
		"bukan JWT":              "k3Jx9_Qm2vN8opaque",
		"kosong":                 "",
	}
	v := signer.Verifier()
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := v.Verify(ctx, token); !errors.Is(err, ErrTokenInvalid) {
				t.Errorf("err = %v, mau ErrTokenInvalid", err)
			}
		})
	}
}

// Test vector RFC 8037 Appendix A.1–A.3.
func TestKeyID_RFC8037(t *testing.T) {
	seed, _ := base64.RawURLEncoding.DecodeString("nWGxne_9WmC6hEr0kuwsxERJxWl7MmkZcDusAxyuf2A")
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)

	jwk := publicJWK(pub)
	if jwk.X != "11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo" {
		t.Errorf("x = %s", jwk.X)
	}
	if jwk.Kid != "kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k" {
		t.Errorf("kid = %s", jwk.Kid)
	}
	if jwk.Kty != "OKP" || jwk.Crv != "Ed25519" || jwk.Alg != "EdDSA" || jwk.Use != "sig" {
		t.Errorf("jwk = %+v", jwk)
	}
}

func TestPrivateKeyPEM(t *testing.T) {
	key := newKey(t)
	data, err := EncodePrivateKeyPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParsePrivateKeyPEM(data)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(key) {
		t.Error("key hasil parse berbeda")
	}

	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(ec)
	for name, input := range map[string][]byte{
		"bukan PEM":     []byte("halo"),
		"key ECDSA":     pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
		"tipe PEM lain": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
	} {
		if _, err := ParsePrivateKeyPEM(input); err == nil {
			t.Errorf("%s: harus ditolak", name)
		}
	}
}
