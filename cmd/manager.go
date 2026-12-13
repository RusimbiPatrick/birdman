package cmd

import (
	"birdman/manager"
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(managerCmd)
	managerCmd.Flags().StringP("host", "H", "0.0.0.0", "Hostname or IP address")
	managerCmd.Flags().IntP("port", "p", 5555, "Port on which to listen")
	managerCmd.Flags().StringP("scheduler", "s", "epvm", "Scheduler: roundrobin, leastallocated (alias greedy), or epvm")
	managerCmd.Flags().StringP("db-type", "d", "memory", "Datastore: memory or persistent (BoltDB)")
	managerCmd.Flags().Duration("node-timeout", 15*time.Second, "Mark a node NotReady after this long without a heartbeat")
}

var managerCmd = &cobra.Command{
	Use:   "manager",
	Short: "Start the manager control plane.",
	Long: `birdman manager command.

The manager accepts tasks and deployments, schedules them onto registered
workers, reconciles desired replica counts, monitors heartbeats and health
checks, and reschedules work after failures.`,
	Run: func(cmd *cobra.Command, args []string) {
		host, _ := cmd.Flags().GetString("host")
		port, _ := cmd.Flags().GetInt("port")
		schedulerType, _ := cmd.Flags().GetString("scheduler")
		dbType, _ := cmd.Flags().GetString("db-type")
		nodeTimeout, _ := cmd.Flags().GetDuration("node-timeout")

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		log.Println("Starting manager.")
		m := manager.New(schedulerType, dbType)
		m.NodeTimeout = nodeTimeout
		api := manager.Api{Address: host, Port: port, Manager: m}

		go m.Reconcile(ctx)
		go m.ProcessTasks(ctx)
		go m.UpdateTasks(ctx)
		go m.DoHealthChecks(ctx)
		go m.MonitorNodes(ctx)

		errCh := make(chan error, 1)
		go func() { errCh <- api.Start() }()

		log.Printf("Starting manager API on http://%s:%d", host, port)
		select {
		case <-ctx.Done():
			log.Println("Shutting down manager")
		case err := <-errCh:
			if err != nil {
				log.Fatalf("Manager API failed: %v", err)
			}
		}

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := api.Shutdown(shutdownCtx); err != nil {
			log.Printf("Manager shutdown failed: %v", err)
		}
	},
}
