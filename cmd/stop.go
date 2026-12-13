package cmd

import (
	"birdman/task"
	"encoding/json"
	"fmt"
	"log"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(stopCmd)
	stopCmd.Flags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
}

var stopCmd = &cobra.Command{
	Use:   "stop <task-name|task-id>",
	Short: "Stop a running task.",
	Long: `birdman stop command.

The stop command asks the manager to stop a task and remove its container. It
accepts either the task name shown by "birdman get tasks" or a task UUID.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		manager, _ := cmd.Flags().GetString("manager")
		id, err := resolveTaskID(manager, args[0])
		if err != nil {
			log.Fatalf("Error resolving task %q: %v", args[0], err)
		}
		if _, err := apiRequest(manager, "DELETE", "/tasks/"+id, nil); err != nil {
			log.Fatalf("Error stopping task %s: %v", args[0], err)
		}
		fmt.Printf("task/%s stopped\n", args[0])
	},
}

// resolveTaskID accepts a UUID or a task name and returns the UUID used by the
// manager API.
func resolveTaskID(managerAddr, ref string) (string, error) {
	if _, err := uuid.Parse(ref); err == nil {
		return ref, nil
	}
	body, err := apiRequest(managerAddr, "GET", "/tasks", nil)
	if err != nil {
		return "", err
	}
	var tasks []*task.Task
	if err := json.Unmarshal(body, &tasks); err != nil {
		return "", fmt.Errorf("decode tasks: %w", err)
	}
	for _, t := range tasks {
		if t.Name == ref {
			return t.ID.String(), nil
		}
	}
	return "", fmt.Errorf("no task named %q", ref)
}
