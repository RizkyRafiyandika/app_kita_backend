package config

import (
	"app-kita/internal/authn"
	"crypto/ed25519"
	"log"
	"os"
	"strings"
)

type JWTConfig struct {
	Key      ed25519.PrivateKey
	Issuer   string
	Audience string
}

func LoadJWT() JWTConfig {
	pemData, source := []byte(os.Getenv("JWT_PRIVATE_KEY")), "JWT_PRIVATE_KEY"
	if len(pemData) > 0 {
		pemData = []byte(strings.ReplaceAll(string(pemData), `\n`, "\n"))
	} else {
		path, err := findInModule(getEnv("JWT_PRIVATE_KEY_FILE", "jwt_private.pem"))
		if err != nil {
			log.Fatalf("Private key JWT tidak ditemukan: %v\n"+
				"Buat dengan `make jwt-key`, atau set JWT_PRIVATE_KEY / JWT_PRIVATE_KEY_FILE.", err)
		}
		if pemData, err = os.ReadFile(path); err != nil {
			log.Fatalf("Gagal membaca private key JWT %s: %v", path, err)
		}
		source = path
	}

	key, err := authn.ParsePrivateKeyPEM(pemData)
	if err != nil {
		log.Fatalf("Private key JWT dari %s tidak valid: %v", source, err)
	}

	return JWTConfig{
		Key:      key,
		Issuer:   getEnv("JWT_ISSUER", "app-kita-api"),
		Audience: getEnv("JWT_AUDIENCE", "app-kita"),
	}
}
