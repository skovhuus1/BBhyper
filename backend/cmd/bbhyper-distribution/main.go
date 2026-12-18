// Dedicated update endpoints of the Management API. Run behind HTTPS.
package main

import (
	"log"
	"net/http"
	"time"
	"virtualization-platform/backend/updatecenter"
)

func main() {
	handler, err := updatecenter.DistributionHandler()
	if err != nil {
		log.Fatal("Missing or invalid update source credentials or release trust keys")
	}
	server := http.Server{
		Addr:              "127.0.0.1:9462",
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
		WriteTimeout:      65 * time.Minute,
		MaxHeaderBytes:    8192,
	}
	log.Fatal(server.ListenAndServe())
}
