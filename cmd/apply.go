package cmd

import (
	"birdman/deployment"
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(applyCmd)
	applyCmd.Flags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
	applyCmd.Flags().StringP("filename", "f", "", "Deployment specification file (required)")
	_ = applyCmd.MarkFlagRequired("filename")
}

var applyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Create or update a deployment.",
	Long: `birdman apply command.

The apply command submits a declarative deployment to the manager. The manager
reconciles the requested replica count and maintains it until the deployment is
deleted or changed.`,
	Run: func(cmd *cobra.Command, args []string) {
		manager, _ := cmd.Flags().GetString("manager")
		filename, _ := cmd.Flags().GetString("filename")

		data, err := os.ReadFile(filename)
		if err != nil {
			log.Fatalf("Error reading %s: %v", filename, err)
		}
		var dep deployment.Deployment
		if err := json.Unmarshal(data, &dep); err != nil {
			log.Fatalf("Error parsing %s: %v", filename, err)
		}
		body, err := json.Marshal(dep)
		if err != nil {
			log.Fatalf("Error encoding deployment: %v", err)
		}
		resp, err := apiRequest(manager, "POST", "/deployments", body)
		if err != nil {
			log.Fatalf("Error applying deployment: %v", err)
		}
		var view deployment.View
		if err := json.Unmarshal(resp, &view); err != nil {
			log.Fatalf("Error decoding response: %v", err)
		}
		fmt.Printf("deployment/%s applied (desired=%d current=%d ready=%d)\n",
			view.Name, view.Status.Desired, view.Status.Current, view.Status.Ready)
	},
}
