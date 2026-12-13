package cmd

import (
	"fmt"
	"log"

	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(deleteCmd)
	deleteCmd.PersistentFlags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
	deleteCmd.AddCommand(deleteDeploymentCmd)
}

var deleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "Delete cluster resources.",
}

var deleteDeploymentCmd = &cobra.Command{
	Use:   "deployment <name>",
	Short: "Delete a deployment and stop its tasks.",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		manager, _ := cmd.Flags().GetString("manager")
		if _, err := apiRequest(manager, "DELETE", "/deployments/"+args[0], nil); err != nil {
			log.Fatalf("Error deleting deployment %s: %v", args[0], err)
		}
		fmt.Printf("deployment/%s deleted\n", args[0])
	},
}
