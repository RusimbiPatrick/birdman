package utils

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"time"

	"birdman/stats"

	"github.com/c9s/goprocinfo/linux"
)

// HTTPWithRetry calls f with exponential backoff, bounding the total
// retry window so a persistent failure does not block forever.
func HTTPWithRetry(f func(string) (*http.Response, error), url string) (*http.Response, error) {
	const maxAttempts = 10
	var resp *http.Response
	var err error
	backoff := 500 * time.Millisecond
	deadline := time.Now().Add(60 * time.Second)
	for i := 0; i < maxAttempts; i++ {
		if time.Now().After(deadline) {
			return resp, fmt.Errorf("exceeded retry deadline for %s: %w", url, err)
		}
		resp, err = f(url)
		if err == nil {
			return resp, nil
		}
		log.Printf("Error calling url %s (attempt %d/%d): %v", url, i+1, maxAttempts, err)
		time.Sleep(backoff)
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
	return resp, fmt.Errorf("request to %s failed after %d attempts: %w", url, maxAttempts, err)
}

// CreateTestServer creates a mock HTTP server for testing.
func CreateTestServer(handler http.Handler) *httptest.Server {
	return httptest.NewServer(handler)
}

// GetStats creates a mock stats object for testing.
func GetStats(diskTotal, diskFree, memTotal, memAvailable uint64, user, nice, sys, idle, iowait, irq, softirq, steal, guest, guestNice uint64) *stats.Stats {
	return &stats.Stats{
		MemStats: &linux.MemInfo{
			MemTotal:     memTotal,
			MemAvailable: memAvailable,
		},
		DiskStats: &linux.Disk{
			All:  diskTotal,
			Free: diskFree,
			Used: diskTotal - diskFree,
		},
		CpuStats: &linux.CPUStat{
			User:      user,
			Nice:      nice,
			System:    sys,
			Idle:      idle,
			IOWait:    iowait,
			IRQ:       irq,
			SoftIRQ:   softirq,
			Steal:     steal,
			Guest:     guest,
			GuestNice: guestNice,
		},
	}
}

// NewStatsHandler creates a handler for serving stats.
func NewStatsHandler(st *stats.Stats) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})
}
