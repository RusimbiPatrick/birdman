// Package scheduler implements pluggable placement policies. All scoring is
// pure and in-memory: nodes carry the capacity and committed allocations that
// the manager refreshes from heartbeats.
package scheduler

import (
	"math"

	"birdman/node"
	"birdman/task"
)

const (
	// LIEB square ice constant
	// https://en.wikipedia.org/wiki/Lieb%27s_square_ice_constant
	LIEB = 1.53960071783900203869

	maxJobsPerNode = 4.0
)

type Scheduler interface {
	SelectCandidateNodes(t task.Task, nodes []*node.Node) []*node.Node
	Score(t task.Task, nodes []*node.Node) map[string]float64
	Pick(scores map[string]float64, candidates []*node.Node) *node.Node
}

// selectCandidateNodes applies hard constraints: the node must be ready, match
// the task's node selector, and have enough free CPU, memory, and disk.
func selectCandidateNodes(t task.Task, nodes []*node.Node) []*node.Node {
	candidates := make([]*node.Node, 0, len(nodes))
	for _, n := range nodes {
		if !n.Ready {
			continue
		}
		if !n.Matches(t.NodeSelector) {
			continue
		}
		if !n.CanFit(t) {
			continue
		}
		candidates = append(candidates, n)
	}
	return candidates
}

func pickLowest(scores map[string]float64, candidates []*node.Node) *node.Node {
	var best *node.Node
	bestScore := math.Inf(1)
	for _, n := range candidates {
		score, ok := scores[n.Name]
		if !ok {
			continue
		}
		if score < bestScore {
			best = n
			bestScore = score
		}
	}
	return best
}

// RoundRobin spreads tasks evenly across ready candidates.
type RoundRobin struct {
	Name       string
	LastWorker int
}

func (r *RoundRobin) SelectCandidateNodes(t task.Task, nodes []*node.Node) []*node.Node {
	return selectCandidateNodes(t, nodes)
}

func (r *RoundRobin) Score(t task.Task, nodes []*node.Node) map[string]float64 {
	scores := make(map[string]float64, len(nodes))
	if len(nodes) == 0 {
		return scores
	}

	next := r.LastWorker % len(nodes)
	for idx, n := range nodes {
		if idx == next {
			scores[n.Name] = 0.1
		} else {
			scores[n.Name] = 1.0
		}
	}
	r.LastWorker = (next + 1) % len(nodes)
	return scores
}

func (r *RoundRobin) Pick(scores map[string]float64, candidates []*node.Node) *node.Node {
	return pickLowest(scores, candidates)
}

// LeastAllocated prefers the node with the lowest average committed
// utilization. This is a spreading policy: it leaves room on every node.
type LeastAllocated struct {
	Name string
}

func (l *LeastAllocated) SelectCandidateNodes(t task.Task, nodes []*node.Node) []*node.Node {
	return selectCandidateNodes(t, nodes)
}

func (l *LeastAllocated) Score(t task.Task, nodes []*node.Node) map[string]float64 {
	scores := make(map[string]float64, len(nodes))
	for _, n := range nodes {
		var total float64
		var dimensions float64
		if n.CPUMilli > 0 {
			total += float64(n.AllocatedCPUMilli) / float64(n.CPUMilli)
			dimensions++
		}
		if n.MemoryBytes > 0 {
			total += float64(n.AllocatedMemoryBytes) / float64(n.MemoryBytes)
			dimensions++
		}
		if n.DiskBytes > 0 {
			total += float64(n.AllocatedDiskBytes) / float64(n.DiskBytes)
			dimensions++
		}
		if dimensions == 0 {
			scores[n.Name] = 0
			continue
		}
		scores[n.Name] = total / dimensions
	}
	return scores
}

func (l *LeastAllocated) Pick(scores map[string]float64, candidates []*node.Node) *node.Node {
	return pickLowest(scores, candidates)
}

// Greedy is retained as an alias for the least-allocated policy so existing
// --scheduler greedy invocations keep working.
type Greedy = LeastAllocated

// Epvm implements the Enhanced PVM marginal-cost algorithm from
// http://www.cnds.jhu.edu/pub/papers/mosix.pdf. The cost of placing a task is
// the increase in a node's exponentially weighted memory, CPU, and job-count
// load. Lower cost wins.
type Epvm struct {
	Name string
}

func (e *Epvm) SelectCandidateNodes(t task.Task, nodes []*node.Node) []*node.Node {
	return selectCandidateNodes(t, nodes)
}

func (e *Epvm) Score(t task.Task, nodes []*node.Node) map[string]float64 {
	scores := make(map[string]float64, len(nodes))

	for _, n := range nodes {
		memoryCost := marginalCost(float64(n.AllocatedMemoryBytes), float64(t.MemoryBytes()), float64(n.MemoryBytes))
		cpuCost := marginalCost(float64(n.AllocatedCPUMilli), float64(t.CpuMilli()), float64(n.CPUMilli))

		currentJobs := float64(n.TaskCount) / maxJobsPerNode
		nextJobs := float64(n.TaskCount+1) / maxJobsPerNode
		jobCost := math.Pow(LIEB, nextJobs) - math.Pow(LIEB, currentJobs)

		scores[n.Name] = memoryCost + cpuCost + jobCost
	}
	return scores
}

func (e *Epvm) Pick(scores map[string]float64, candidates []*node.Node) *node.Node {
	return pickLowest(scores, candidates)
}

// marginalCost returns the increase in LIEB^load when request is added to
// alreadyAllocated. A zero capacity means the dimension is not accounted.
func marginalCost(alreadyAllocated, request, capacity float64) float64 {
	if capacity <= 0 {
		return 0
	}
	before := alreadyAllocated / capacity
	after := (alreadyAllocated + request) / capacity
	return math.Pow(LIEB, after) - math.Pow(LIEB, before)
}

func calculateLoad(usage float64, capacity float64) float64 {
	if capacity == 0 {
		return 0
	}
	return usage / capacity
}
