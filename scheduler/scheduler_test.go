package scheduler

import (
	"testing"

	"birdman/node"
	"birdman/task"
)

const (
	mib = int64(1024 * 1024)
	gib = int64(1024 * 1024 * 1024)
)

func testNodes() []*node.Node {
	return []*node.Node{
		{
			Name: "node-1", Ready: true,
			CPUMilli: 4000, MemoryBytes: 4096 * mib, DiskBytes: 100 * gib,
			AllocatedCPUMilli: 1000, AllocatedMemoryBytes: 2048 * mib, AllocatedDiskBytes: 10 * gib,
			TaskCount: 1,
		},
		{
			Name: "node-2", Ready: true,
			CPUMilli: 4000, MemoryBytes: 4096 * mib, DiskBytes: 100 * gib,
			AllocatedCPUMilli: 500, AllocatedMemoryBytes: 512 * mib, AllocatedDiskBytes: 5 * gib,
			TaskCount: 1,
		},
		{
			Name: "node-3", Ready: false,
			CPUMilli: 4000, MemoryBytes: 4096 * mib, DiskBytes: 100 * gib,
		},
	}
}

func nodeByName(nodes []*node.Node, name string) *node.Node {
	for _, n := range nodes {
		if n.Name == name {
			return n
		}
	}
	return nil
}

func TestSelectCandidateNodesFilters(t *testing.T) {
	nodes := testNodes()

	got := selectCandidateNodes(task.Task{}, nodes)
	if len(got) != 2 {
		t.Fatalf("ready filter: got %d candidates, want 2", len(got))
	}
	if nodeByName(got, "node-3") != nil {
		t.Error("NotReady node should be filtered out")
	}

	// node-1 has 2048 MiB free, node-2 has 3584 MiB free.
	big := task.Task{Memory: 3000}
	got = selectCandidateNodes(big, nodes)
	if len(got) != 1 || got[0].Name != "node-2" {
		t.Errorf("memory filter: got %v, want [node-2]", names(got))
	}

	selector := task.Task{NodeSelector: map[string]string{"zone": "b"}}
	nodes[1].Labels = map[string]string{"zone": "b"}
	got = selectCandidateNodes(selector, nodes)
	if len(got) != 1 || got[0].Name != "node-2" {
		t.Errorf("selector filter: got %v, want [node-2]", names(got))
	}

	cpu := task.Task{Cpu: 3.1}
	got = selectCandidateNodes(cpu, nodes)
	if len(got) != 1 || got[0].Name != "node-2" {
		t.Errorf("cpu filter: got %v, want [node-2]", names(got))
	}
}

func TestRoundRobinCyclesThroughCandidates(t *testing.T) {
	r := &RoundRobin{Name: "rr"}
	nodes := testNodes()[:2]

	seen := map[string]int{}
	for i := 0; i < 6; i++ {
		candidates := r.SelectCandidateNodes(task.Task{}, nodes)
		scores := r.Score(task.Task{}, candidates)
		picked := r.Pick(scores, candidates)
		if picked == nil {
			t.Fatal("Pick returned nil")
		}
		seen[picked.Name]++
	}

	if seen["node-1"] != 3 || seen["node-2"] != 3 {
		t.Errorf("round robin distribution = %v, want 3 and 3", seen)
	}
}

func TestLeastAllocatedPrefersRoomierNode(t *testing.T) {
	l := &LeastAllocated{Name: "least"}
	nodes := testNodes()[:2] // node-2 has lower utilization in every dimension

	scores := l.Score(task.Task{}, nodes)
	if scores["node-2"] >= scores["node-1"] {
		t.Fatalf("scores = %v, want node-2 lower than node-1", scores)
	}
	if got := l.Pick(scores, nodes); got == nil || got.Name != "node-2" {
		t.Errorf("picked %v, want node-2", got)
	}
}

func TestEpvmPrefersRoomierNode(t *testing.T) {
	e := &Epvm{Name: "epvm"}
	nodes := testNodes()[:2]

	scores := e.Score(task.Task{Cpu: 0.5, Memory: 512}, nodes)
	if scores["node-2"] >= scores["node-1"] {
		t.Fatalf("scores = %v, want node-2 cheaper than node-1", scores)
	}
	if got := e.Pick(scores, nodes); got == nil || got.Name != "node-2" {
		t.Errorf("picked %v, want node-2", got)
	}
}

func TestPickSkipsMissingScores(t *testing.T) {
	nodes := testNodes()[:2]
	scores := map[string]float64{"node-2": 0.5}
	if got := pickLowest(scores, nodes); got == nil || got.Name != "node-2" {
		t.Errorf("picked %v, want node-2", got)
	}

	scores = map[string]float64{"node-1": 0}
	if got := pickLowest(scores, nodes); got == nil || got.Name != "node-1" {
		t.Errorf("picked %v, want node-1", got)
	}
	if got := pickLowest(map[string]float64{}, nodes); got != nil {
		t.Errorf("picked %v with no scores, want nil", got)
	}
}

func TestZeroRequestsFit(t *testing.T) {
	nodes := testNodes()
	if got := selectCandidateNodes(task.Task{}, nodes); len(got) != 2 {
		t.Errorf("zero-request task should fit both ready nodes, got %d", len(got))
	}
}

func names(nodes []*node.Node) []string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Name)
	}
	return out
}
