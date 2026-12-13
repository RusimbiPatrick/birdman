package cmd

import (
	"os"

	"github.com/spf13/cobra"
)

// rootCmd is the base command for the Birdman CLI.
var rootCmd = &cobra.Command{
	Use:   "birdman",
	Short: "A tiny first-principles Kubernetes for Docker containers",
	Long: `Birdman is a minimal container orchestrator.

A manager schedules declarative deployments and one-off tasks onto
self-registering workers, then reconciles the cluster toward the desired state.
Workers execute tasks as Docker containers and report capacity and health back
to the manager.`,
}

// Execute runs the CLI and exits non-zero on failure.
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}
