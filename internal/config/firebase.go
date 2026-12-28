package config

import (
	"context"
	"log"
	"os"
	"strings"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"
)

func InitFirebase() *messaging.Client {
	ctx := context.Background()

	var opt option.ClientOption
	if rawJSON := strings.TrimSpace(os.Getenv("FIREBASE_CREDENTIALS_JSON")); rawJSON != "" {
		opt = option.WithAuthCredentialsJSON(option.ServiceAccount, []byte(rawJSON))
	} else {
		credFile, err := findInModule(getEnv("FIREBASE_CREDENTIALS", "serviceAccountKey.json"))
		if err != nil {
			log.Fatalf("File kredensial Firebase tidak ditemukan: %v\n"+
				"Taruh serviceAccountKey.json di root repo, set FIREBASE_CREDENTIALS_JSON, atau set FIREBASE_CREDENTIALS ke path absolut.", err)
		}
		opt = option.WithAuthCredentialsFile(option.ServiceAccount, credFile)
	}

	app, err := firebase.NewApp(ctx, nil, opt)
	if err != nil {
		log.Fatalf("Gagal inisialisasi Firebase App: %v", err)
	}

	fcmClient, err := app.Messaging(ctx)
	if err != nil {
		log.Fatalf("Gagal mendapatkan FCM Client: %v", err)
	}

	return fcmClient
}
