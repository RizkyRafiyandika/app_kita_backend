package authn

import (
	"context"
	"crypto/ed25519"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// accessTokenType dipasang di header "typ" (RFC 9068 §2.1) supaya JWT jenis lain yang
// kebetulan ditandatangani key yang sama tidak bisa dipakai sebagai access token.
const accessTokenType = "at+jwt"

const (
	defaultAccessTTL = 15 * time.Minute
	defaultLeeway    = 30 * time.Second
)

type Options struct {
	Issuer    string        // klaim "iss": siapa yang menerbitkan
	Audience  string        // klaim "aud": untuk siapa token ini berlaku
	AccessTTL time.Duration // umur access token, default 15 menit
	Leeway    time.Duration // toleransi jam antar-server yang melenceng, default 30 detik
	Now       func() time.Time
}

func (o Options) withDefaults() Options {
	if o.AccessTTL <= 0 {
		o.AccessTTL = defaultAccessTTL
	}
	if o.Leeway <= 0 {
		o.Leeway = defaultLeeway
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

type accessClaims struct {
	SessionID string `json:"sid"`
	DeviceID  string `json:"did"`
	jwt.RegisteredClaims
}

// Signer menerbitkan access token JWT bertanda tangan Ed25519. Hanya API auth yang memegang
// private key; service lain cukup public key dari JWKS.
type Signer struct {
	key  ed25519.PrivateKey
	kid  string
	opts Options
}

func NewSigner(key ed25519.PrivateKey, opts Options) *Signer {
	return &Signer{
		key:  key,
		kid:  KeyID(key.Public().(ed25519.PublicKey)),
		opts: opts.withDefaults(),
	}
}

func (s *Signer) Issue(p Principal, now time.Time) (string, time.Time, error) {
	// Klaim waktu JWT berpresisi detik; potong juga expiresAt supaya sama dengan isi token.
	expiresAt := now.Add(s.opts.AccessTTL).Truncate(time.Second)

	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, accessClaims{
		SessionID: p.SessionID,
		DeviceID:  p.DeviceID,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.opts.Issuer,
			Subject:   p.UserID,
			Audience:  jwt.ClaimStrings{s.opts.Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
		},
	})
	token.Header["kid"] = s.kid
	token.Header["typ"] = accessTokenType

	signed, err := token.SignedString(s.key)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expiresAt, nil
}

// PublicKeys adalah key set untuk verifikasi, dipetakan per kid.
func (s *Signer) PublicKeys() map[string]ed25519.PublicKey {
	return map[string]ed25519.PublicKey{s.kid: s.key.Public().(ed25519.PublicKey)}
}

// Verifier memverifikasi token terbitan signer ini sendiri.
func (s *Signer) Verifier() *JWTVerifier {
	return NewVerifier(s.PublicKeys(), s.opts)
}

func (s *Signer) JWKS() JWKS {
	return JWKS{Keys: []JWK{publicJWK(s.key.Public().(ed25519.PublicKey))}}
}

// JWTVerifier memverifikasi access token hanya dengan public key: tanpa DB dan tanpa private
// key. Service lain membuat JWTVerifier yang sama dari JWKS milik API ini.
type JWTVerifier struct {
	keys   map[string]ed25519.PublicKey
	parser *jwt.Parser
}

func NewVerifier(keys map[string]ed25519.PublicKey, opts Options) *JWTVerifier {
	opts = opts.withDefaults()
	return &JWTVerifier{
		keys: keys,
		parser: jwt.NewParser(
			// Kunci algoritma ke EdDSA. Tanpa ini, token ber-"alg":"none" atau HS256 yang
			// "ditandatangani" dengan public key (yang memang publik) bisa lolos.
			jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
			jwt.WithIssuer(opts.Issuer),
			jwt.WithAudience(opts.Audience),
			jwt.WithExpirationRequired(),
			jwt.WithIssuedAt(),
			jwt.WithLeeway(opts.Leeway),
			jwt.WithTimeFunc(opts.Now),
		),
	}
}

func (v *JWTVerifier) Verify(_ context.Context, raw string) (Principal, error) {
	var claims accessClaims
	// Parser memeriksa algoritma dan tanda tangan lebih dulu, baru klaim waktu. Jadi token palsu
	// yang sudah kedaluwarsa tetap ditolak sebagai invalid, bukan expired.
	_, err := v.parser.ParseWithClaims(raw, &claims, v.keyFor)
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return Principal{}, ErrTokenExpired
	case err != nil:
		return Principal{}, ErrTokenInvalid
	}

	if claims.Subject == "" || claims.SessionID == "" || claims.DeviceID == "" {
		return Principal{}, ErrTokenInvalid
	}
	return Principal{UserID: claims.Subject, SessionID: claims.SessionID, DeviceID: claims.DeviceID}, nil
}

func (v *JWTVerifier) keyFor(t *jwt.Token) (any, error) {
	if typ, _ := t.Header["typ"].(string); typ != accessTokenType {
		return nil, errors.New("typ bukan " + accessTokenType)
	}
	kid, _ := t.Header["kid"].(string)
	key, ok := v.keys[kid]
	if !ok {
		return nil, errors.New("kid tidak dikenal")
	}
	return key, nil
}
