// Command httprulesrv runs the rule management HTTP service.
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"example.com/feedback/task-46920/internal/httpapi"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	alphabet := flag.String("alphabet", httpapi.DefaultAlphabet, "finite service alphabet")
	flag.Parse()

	srv, err := httpapi.New(*alphabet, 0)
	if err != nil {
		log.Fatalf("invalid alphabet: %v", err)
	}
	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("rule service listening on %s (alphabet %q)", *addr, *alphabet)
	if err := httpServer.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
