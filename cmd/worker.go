package cmd

import (
	"birdman/worker"
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(workerCmd)
	workerCmd.Flags().StringP("host", "H", "0.0.0.0", "Hostname or IP address to bind")
	workerCmd.Flags().IntP("port", "p", 5556, "Port on which to listen")
	workerCmd.Flags().StringP("name", "n", fmt.Sprintf("worker-%s", uuid.New().String()[:8]), "Name of the worker")
	workerCmd.Flags().StringP("manager", "m", "localhost:5555", "Manager to register with")
	workerCmd.Flags().StringP("advertise", "a", "", "Address the manager should use to reach this worker (default: host:port)")
	workerCmd.Flags().StringP("labels", "l", "", "Node labels as comma-separated key=value pairs")
	workerCmd.Flags().StringP("db-type", "d", "memory", "Type of datastore to use for tasks (\"memory\" or \"persistent\")")
}

var workerCmd = &cobra.Command{
	Use:   "worker",
	Short: "Start a worker node.",
	Long: `birdman worker command.

The worker registers itself with the manager, advertises its capacity and
labels, and runs Docker containers assigned by the scheduler.`,
	Run: func(cmd *cobra.Command, args []string) {
		host, _ := cmd.Flags().GetString("host")
		port, _ := cmd.Flags().GetInt("port")
		name, _ := cmd.Flags().GetString("name")
		managerAddr, _ := cmd.Flags().GetString("manager")
		advertise, _ := cmd.Flags().GetString("advertise")
		rawLabels, _ := cmd.Flags().GetString("labels")
		dbType, _ := cmd.Flags().GetString("db-type")

		labels, err := parseLabels(rawLabels)
		if err != nil {
			log.Fatalf("Invalid labels: %v", err)
		}
		if advertise == "" {
			advertise = advertiseAddress(host, port)
		}

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		log.Println("Starting worker.")
		w := worker.New(name, advertise, normalizeURL(managerAddr), labels, dbType)
		api := worker.Api{Address: host, Port: port, Worker: w}

		go w.RunTasks(ctx)
		go w.CollectStats(ctx)
		go w.UpdateTasks(ctx)
		go w.Heartbeat(ctx)

		errCh := make(chan error, 1)
		go func() { errCh <- api.Start() }()

		log.Printf("Starting worker API on http://%s:%d (advertised as %s)", host, port, advertise)
		select {
		case <-ctx.Done():
			log.Println("Shutting down worker")
		case err := <-errCh:
			if err != nil {
				log.Fatalf("Worker API failed: %v", err)
			}
		}

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := api.Shutdown(shutdownCtx); err != nil {
			log.Printf("Worker shutdown failed: %v", err)
		}
	},
}
