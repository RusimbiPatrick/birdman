// Package node tracks worker capacity and the resources the manager has
// committed to tasks on each worker.
package node

import (
	"time"

	"birdman/task"
)

// Heartbeat is the payload a worker sends to the manager every few seconds.
// Capacity is reported in absolute units: millicores, bytes, and bytes.
type Heartbeat struct {
	Name        string            `json:"name"`
	Address     string            `json:"address"` // host:port of the worker API
	CPUMilli    int64             `json:"cpuMilli"`
	MemoryBytes int64             `json:"memoryBytes"`
	DiskBytes   int64             `json:"diskBytes"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// Node is a scheduler-visible worker. Allocated fields are derived from active
// tasks by the manager and are not reported by the worker.
type Node struct {
	Name                 string            `json:"name"`
	Address              string            `json:"address"`
	Labels               map[string]string `json:"labels,omitempty"`
	Ready                bool              `json:"ready"`
	LastHeartbeat        time.Time         `json:"lastHeartbeat"`
	CPUMilli             int64             `json:"cpuMilli"`
	MemoryBytes          int64             `json:"memoryBytes"`
	DiskBytes            int64             `json:"diskBytes"`
	AllocatedCPUMilli    int64             `json:"allocatedCpuMilli"`
	AllocatedMemoryBytes int64             `json:"allocatedMemoryBytes"`
	AllocatedDiskBytes   int64             `json:"allocatedDiskBytes"`
	TaskCount            int               `json:"taskCount"`
}

func New(name, address string, labels map[string]string) *Node {
	return &Node{
		Name:    name,
		Address: address,
		Labels:  labels,
	}
}

// Heartbeat updates liveness and capacity without touching allocations.
func (n *Node) Heartbeat(hb Heartbeat) {
	n.Address = hb.Address
	n.Labels = hb.Labels
	n.CPUMilli = hb.CPUMilli
	n.MemoryBytes = hb.MemoryBytes
	n.DiskBytes = hb.DiskBytes
	n.Ready = true
	n.LastHeartbeat = time.Now().UTC()
}

func (n *Node) FreeCPUMilli() int64 {
	return n.CPUMilli - n.AllocatedCPUMilli
}

func (n *Node) FreeMemoryBytes() int64 {
	return n.MemoryBytes - n.AllocatedMemoryBytes
}

func (n *Node) FreeDiskBytes() int64 {
	return n.DiskBytes - n.AllocatedDiskBytes
}

// Matches reports whether the node has every label in the selector.
func (n *Node) Matches(selector map[string]string) bool {
	for key, want := range selector {
		if got, ok := n.Labels[key]; !ok || got != want {
			return false
		}
	}
	return true
}

// CanFit reports whether the node has enough uncommitted capacity for a task.
// A zero capacity means the resource is not accounted for that node.
func (n *Node) CanFit(t task.Task) bool {
	if t.CpuMilli() > 0 && n.CPUMilli > 0 && n.FreeCPUMilli() < t.CpuMilli() {
		return false
	}
	if t.MemoryBytes() > 0 && n.MemoryBytes > 0 && n.FreeMemoryBytes() < t.MemoryBytes() {
		return false
	}
	if t.DiskBytes() > 0 && n.DiskBytes > 0 && n.FreeDiskBytes() < t.DiskBytes() {
		return false
	}
	return true
}

// Reserve commits a task's requests to the node.
func (n *Node) Reserve(t task.Task) {
	n.AllocatedCPUMilli += t.CpuMilli()
	n.AllocatedMemoryBytes += t.MemoryBytes()
	n.AllocatedDiskBytes += t.DiskBytes()
	n.TaskCount++
}

// Release returns a task's requests to the node.
func (n *Node) Release(t task.Task) {
	n.AllocatedCPUMilli -= t.CpuMilli()
	n.AllocatedMemoryBytes -= t.MemoryBytes()
	n.AllocatedDiskBytes -= t.DiskBytes()
	if n.AllocatedCPUMilli < 0 {
		n.AllocatedCPUMilli = 0
	}
	if n.AllocatedMemoryBytes < 0 {
		n.AllocatedMemoryBytes = 0
	}
	if n.AllocatedDiskBytes < 0 {
		n.AllocatedDiskBytes = 0
	}
	if n.TaskCount > 0 {
		n.TaskCount--
	}
}

// Clone returns a copy safe to serialize outside the manager lock.
func (n *Node) Clone() *Node {
	labels := make(map[string]string, len(n.Labels))
	for k, v := range n.Labels {
		labels[k] = v
	}
	clone := *n
	clone.Labels = labels
	return &clone
}
