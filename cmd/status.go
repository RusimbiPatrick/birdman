package cmd

import (
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(statusCmd)
	statusCmd.Flags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
}

var statusCmd = &cobra.Command{
	Use:        "status",
	Short:      "List tasks (deprecated alias for get tasks).",
	Deprecated: "use \"birdman get tasks\" instead.",
	Run:        runGetTasks,
}
