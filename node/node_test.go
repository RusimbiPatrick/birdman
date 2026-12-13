package node

import (
	"testing"

	"birdman/task"
)

func TestCanFitReserveRelease(t *testing.T) {
	n := New("n1", "127.0.0.1:5556", nil)
	n.CPUMilli = 2000
	n.MemoryBytes = 1024 * 1024 * 1024
	n.DiskBytes = 10 * 1024 * 1024 * 1024
	n.Ready = true

	tt := task.Task{Cpu: 0.5, Memory: 512, Disk: 2}
	if !n.CanFit(tt) {
		t.Fatal("empty node should fit task")
	}
	n.Reserve(tt)
	if n.AllocatedCPUMilli != 500 || n.AllocatedMemoryBytes != 512*1024*1024 || n.TaskCount != 1 {
		t.Fatalf("unexpected allocation: %+v", n)
	}
	tooBig := tt
	tooBig.Memory = 513
	if n.CanFit(tooBig) {
		t.Error("node should not fit a task larger than remaining memory")
	}
	n.Release(tt)
	if n.AllocatedCPUMilli != 0 || n.AllocatedMemoryBytes != 0 || n.TaskCount != 0 {
		t.Fatalf("release did not clear allocation: %+v", n)
	}
}

func TestMatches(t *testing.T) {
	n := New("n1", "", map[string]string{"zone": "a", "disk": "ssd"})
	if !n.Matches(nil) {
		t.Error("empty selector should match")
	}
	if !n.Matches(map[string]string{"zone": "a"}) {
		t.Error("matching selector should match")
	}
	if n.Matches(map[string]string{"zone": "b"}) {
		t.Error("wrong label value should not match")
	}
	if n.Matches(map[string]string{"missing": "x"}) {
		t.Error("missing label should not match")
	}
}

func TestHeartbeatMarksReady(t *testing.T) {
	n := New("n1", "", nil)
	if n.Ready {
		t.Fatal("new node should start NotReady")
	}
	n.Heartbeat(Heartbeat{
		Name: "n1", Address: "10.0.0.1:5556",
		CPUMilli: 8000, MemoryBytes: 16 * 1024 * 1024 * 1024, DiskBytes: 100 * 1024 * 1024 * 1024,
		Labels: map[string]string{"zone": "a"},
	})
	if !n.Ready || n.Address != "10.0.0.1:5556" || n.CPUMilli != 8000 {
		t.Fatalf("heartbeat not applied: %+v", n)
	}
	if n.LastHeartbeat.IsZero() {
		t.Error("LastHeartbeat should be set")
	}
}

func TestCloneCopiesLabels(t *testing.T) {
	n := New("n1", "", map[string]string{"zone": "a"})
	clone := n.Clone()
	clone.Labels["zone"] = "b"
	if n.Labels["zone"] != "a" {
		t.Error("clone shares label map with original")
	}
}
