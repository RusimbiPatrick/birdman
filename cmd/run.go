package cmd

import (
	"birdman/task"
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(runCmd)
	runCmd.Flags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
	runCmd.Flags().StringP("filename", "f", "", "Task specification file (required)")
	_ = runCmd.MarkFlagRequired("filename")
}

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Submit a standalone task.",
	Long: `birdman run command.

The run command submits a one-off task to the manager. If the task later fails,
the manager retries it up to three times. Use apply for long-running,
replica-managed workloads.`,
	Run: func(cmd *cobra.Command, args []string) {
		manager, _ := cmd.Flags().GetString("manager")
		filename, _ := cmd.Flags().GetString("filename")

		data, err := os.ReadFile(filename)
		if err != nil {
			log.Fatalf("Error reading %s: %v", filename, err)
		}
		body, err := apiRequest(manager, "POST", "/tasks", data)
		if err != nil {
			log.Fatalf("Error submitting task: %v", err)
		}
		var created task.Task
		if err := json.Unmarshal(body, &created); err != nil {
			log.Fatalf("Error decoding response: %v", err)
		}
		fmt.Printf("task/%s submitted (%s)\n", created.Name, created.ID)
	},
}
