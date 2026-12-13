package task

import "fmt"

type State int

const (
	Pending State = iota
	Scheduled
	Running
	Completed
	Failed
)

var stateNames = []string{
	"Pending",
	"Scheduled",
	"Running",
	"Completed",
	"Failed",
}

func (s State) String() string {
	if s < 0 || int(s) >= len(stateNames) {
		return fmt.Sprintf("State(%d)", int(s))
	}
	return stateNames[s]
}

var stateTransitionMap = map[State][]State{
	Pending:   []State{Scheduled, Completed},
	Scheduled: []State{Scheduled, Running, Failed, Completed},
	Running:   []State{Running, Completed, Failed, Scheduled},
	Completed: []State{},
	Failed:    []State{Scheduled, Completed},
}

func Contains(states []State, state State) bool {
	for _, s := range states {
		if s == state {
			return true
		}
	}
	return false
}

func ValidStateTransition(src State, dst State) bool {
	return Contains(stateTransitionMap[src], dst)
}
