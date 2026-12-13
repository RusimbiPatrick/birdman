package cmd

import (
	"birdman/deployment"
	"birdman/node"
	"birdman/task"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/docker/go-units"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(getCmd)
	getCmd.PersistentFlags().StringP("manager", "m", "localhost:5555", "Manager to talk to")
	getCmd.AddCommand(getTasksCmd, getDeploymentsCmd, getNodesCmd)
}

var getCmd = &cobra.Command{
	Use:   "get",
	Short: "Display cluster resources.",
	Long:  "Display tasks, deployments, or nodes known to the manager.",
}

var getTasksCmd = &cobra.Command{
	Use:   "tasks",
	Short: "List tasks.",
	Run:   runGetTasks,
}

var getDeploymentsCmd = &cobra.Command{
	Use:   "deployments",
	Short: "List deployments.",
	Run: func(cmd *cobra.Command, args []string) {
		manager, _ := cmd.Flags().GetString("manager")
		body, err := apiRequest(manager, "GET", "/deployments", nil)
		if err != nil {
			log.Fatalf("Error listing deployments: %v", err)
		}
		var views []deployment.View
		if err := json.Unmarshal(body, &views); err != nil {
			log.Fatalf("Error decoding deployments: %v", err)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', tabwriter.TabIndent)
		fmt.Fprintln(w, "NAME\tDESIRED\tCURRENT\tREADY\tAVAILABLE\tAGE")
		for _, d := range views {
			age := "-"
			if !d.CreatedAt.IsZero() {
				age = units.HumanDuration(time.Since(d.CreatedAt))
			}
			fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%s\n",
				d.Name, d.Status.Desired, d.Status.Current, d.Status.Ready, d.Status.Available, age)
		}
		w.Flush()
	},
}

var getNodesCmd = &cobra.Command{
	Use:   "nodes",
	Short: "List registered nodes.",
	Run:   runGetNodes,
}

func runGetTasks(cmd *cobra.Command, args []string) {
	manager, _ := cmd.Flags().GetString("manager")
	body, err := apiRequest(manager, "GET", "/tasks", nil)
	if err != nil {
		log.Fatalf("Error listing tasks: %v", err)
	}
	var tasks []*task.Task
	if err := json.Unmarshal(body, &tasks); err != nil {
		log.Fatalf("Error decoding tasks: %v", err)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Name < tasks[j].Name })

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', tabwriter.TabIndent)
	fmt.Fprintln(w, "NAME\tSTATE\tOWNER\tWORKER\tCPU\tMEMORY\tPORTS\tAGE")
	for _, t := range tasks {
		owner := t.OwnerID
		if owner == "" {
			owner = "-"
		}
		worker := t.Worker
		if worker == "" {
			worker = "-"
		}
		ports := "-"
		if len(t.HostPorts) > 0 {
			var values []string
			for port, hostPort := range t.HostPorts {
				values = append(values, fmt.Sprintf("%s->%s", port, hostPort))
			}
			sort.Strings(values)
			ports = strings.Join(values, ",")
		}
		state := t.State.String()
		if t.Deleting {
			state += "*"
		}
		age := "-"
		created := t.CreatedAt
		if created.IsZero() {
			created = t.StartTime
		}
		if !created.IsZero() {
			age = units.HumanDuration(time.Since(created))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%.2f\t%dMi\t%s\t%s\n",
			t.Name, state, owner, worker, t.Cpu, t.Memory, ports, age)
	}
	w.Flush()
}

func runGetNodes(cmd *cobra.Command, args []string) {
	manager, _ := cmd.Flags().GetString("manager")
	body, err := apiRequest(manager, "GET", "/nodes", nil)
	if err != nil {
		log.Fatalf("Error listing nodes: %v", err)
	}
	var nodes []*node.Node
	if err := json.Unmarshal(body, &nodes); err != nil {
		log.Fatalf("Error decoding nodes: %v", err)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', tabwriter.TabIndent)
	fmt.Fprintln(w, "NAME\tREADY\tCPU\tMEMORY\tDISK\tTASKS\tADDRESS\tLABELS")
	for _, n := range nodes {
		ready := "False"
		if n.Ready {
			ready = "True"
		}
		labels := "-"
		if len(n.Labels) > 0 {
			var pairs []string
			for k, v := range n.Labels {
				pairs = append(pairs, k+"="+v)
			}
			sort.Strings(pairs)
			labels = strings.Join(pairs, ",")
		}
		fmt.Fprintf(w, "%s\t%s\t%d/%dm\t%d/%dMi\t%d/%dGi\t%d\t%s\t%s\n",
			n.Name, ready,
			n.AllocatedCPUMilli, n.CPUMilli,
			n.AllocatedMemoryBytes/1024/1024, n.MemoryBytes/1024/1024,
			n.AllocatedDiskBytes/1024/1024/1024, n.DiskBytes/1024/1024/1024,
			n.TaskCount, n.Address, labels)
	}
	w.Flush()
}
