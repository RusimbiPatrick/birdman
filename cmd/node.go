package cmd

import (
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(nodeCmd)
	nodeCmd.Flags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
}

var nodeCmd = &cobra.Command{
	Use:        "node",
	Short:      "List registered nodes (deprecated alias for get nodes).",
	Deprecated: "use \"birdman get nodes\" instead.",
	Run:        runGetNodes,
}
