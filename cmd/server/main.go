package main

import (
	"log"
	"os"
	"strings"

	"qqsg-jt-check/internal/remote"
)

func main() {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "9090"
	}

	dataPath := strings.TrimSpace(os.Getenv("DATA_PATH"))
	if dataPath == "" {
		dataPath = "data/remote_records.json"
	}

	apiKey := strings.TrimSpace(os.Getenv("API_KEY"))

	napcatURL := strings.TrimSpace(os.Getenv("NAPCAT_URL"))
	napcatToken := strings.TrimSpace(os.Getenv("NAPCAT_TOKEN"))

	log.Printf("starting remote server on :%s (data=%s)", port, dataPath)

	srv := remote.NewServer(dataPath, port, apiKey, napcatURL, napcatToken)
	if err := srv.Run(); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
