package manager

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

type ErrResponse struct {
	HTTPStatusCode int    `json:"httpStatusCode"`
	Message        string `json:"message"`
}

type Api struct {
	Address string
	Port    int
	Manager *Manager
	Router  *chi.Mux
	Server  *http.Server
}

func (a *Api) initRouter() {
	a.Router = chi.NewRouter()
	a.Router.Get("/healthz", a.HealthHandler)

	a.Router.Route("/tasks", func(r chi.Router) {
		r.Post("/", a.StartTaskHandler)
		r.Get("/", a.GetTasksHandler)
		r.Route("/{taskID}", func(r chi.Router) {
			r.Get("/", a.GetTaskHandler)
			r.Delete("/", a.StopTaskHandler)
		})
	})
	a.Router.Route("/nodes", func(r chi.Router) {
		r.Get("/", a.GetNodesHandler)
		r.Post("/heartbeat", a.HeartbeatHandler)
	})
	a.Router.Route("/deployments", func(r chi.Router) {
		r.Post("/", a.CreateDeploymentHandler)
		r.Get("/", a.GetDeploymentsHandler)
		r.Route("/{name}", func(r chi.Router) {
			r.Get("/", a.GetDeploymentHandler)
			r.Delete("/", a.DeleteDeploymentHandler)
		})
	})
}

// Start runs the manager HTTP server. It blocks until the server is shut down
// or fails to start.
func (a *Api) Start() error {
	a.initRouter()
	a.Server = &http.Server{
		Addr:              fmt.Sprintf("%s:%d", a.Address, a.Port),
		Handler:           a.Router,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	if err := a.Server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen and serve: %w", err)
	}
	return nil
}

// Shutdown gracefully stops the HTTP server.
func (a *Api) Shutdown(ctx context.Context) error {
	if a.Server == nil {
		return nil
	}
	return a.Server.Shutdown(ctx)
}
