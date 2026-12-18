// Dedicated update endpoints of the Management API. Run behind HTTPS.
package main

import (
	"log"
	"net/http"
	"os"
	"time"
	"virtualization-platform/update-engine"
)

func main() {
	keys, err := update.LoadPublicKeys("/etc/bbhyper-distribution/update-keys")
	if err != nil {
		log.Fatal("Missing or invalid release trust keys")
	}
	handler := update.DistributionAPI("/var/lib/bbhyper-distribution", keys, os.Getenv("BBHYPER_SEED_MANIFEST"))
	server := http.Server{
		Addr:              "127.0.0.1:9462",
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Minute,
		IdleTimeout:       60 * time.Second,
		WriteTimeout:      65 * time.Minute,
		MaxHeaderBytes:    8192,
	}
	log.Fatal(server.ListenAndServe())
}
