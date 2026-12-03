package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
)

type Message struct {
	Msg string
}

func main() {
	r := chi.NewRouter()
	r.Post("/", func(w http.ResponseWriter, r *http.Request) {
		d := json.NewDecoder(r.Body)
		m := Message{}
		if err := d.Decode(&m); err != nil {
			http.Error(w, "Unable to decode request body", http.StatusBadRequest)
			return
		}
		log.Printf("Received message: %v", m.Msg)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(m)
	})
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("Health check called")
		w.Write([]byte("OK"))
	})
	r.Get("/healthfail", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("Health check failed")
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	})

	srv := &http.Server{
		Addr:              "0.0.0.0:7777",
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Println("Listening on http://localhost:7777")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("ListenAndServe: %v", err)
		}
	}()

	// Setup handler for graceful shutdown. SIGKILL cannot be caught and is
	// intentionally omitted.
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	<-c

	log.Println("Shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatalf("Server shutdown failed: %v", err)
	}
}
