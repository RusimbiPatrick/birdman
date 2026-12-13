package task

import "testing"

func TestResourceConversions(t *testing.T) {
	tests := []struct {
		name       string
		task       Task
		wantCPU    int64
		wantMemory int64
		wantDisk   int64
	}{
		{
			name:       "quarter core and binary units",
			task:       Task{Cpu: 0.25, Memory: 64, Disk: 2},
			wantCPU:    250,
			wantMemory: 64 * 1024 * 1024,
			wantDisk:   2 * 1024 * 1024 * 1024,
		},
		{
			name:       "fractional cores round to millicores",
			task:       Task{Cpu: 1.5},
			wantCPU:    1500,
			wantMemory: 0,
			wantDisk:   0,
		},
		{
			name: "zero and negative requests become zero",
			task: Task{Cpu: -1, Memory: -1, Disk: -1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.task.CpuMilli(); got != tt.wantCPU {
				t.Errorf("CpuMilli() = %d, want %d", got, tt.wantCPU)
			}
			if got := tt.task.MemoryBytes(); got != tt.wantMemory {
				t.Errorf("MemoryBytes() = %d, want %d", got, tt.wantMemory)
			}
			if got := tt.task.DiskBytes(); got != tt.wantDisk {
				t.Errorf("DiskBytes() = %d, want %d", got, tt.wantDisk)
			}
		})
	}
}

func TestStateClassification(t *testing.T) {
	for _, s := range []State{Pending, Scheduled, Running} {
		if !taskWithState(s).Active() {
			t.Errorf("%v should be active", s)
		}
		if taskWithState(s).Terminal() {
			t.Errorf("%v should not be terminal", s)
		}
	}
	for _, s := range []State{Completed, Failed} {
		if !taskWithState(s).Terminal() {
			t.Errorf("%v should be terminal", s)
		}
		if taskWithState(s).Active() {
			t.Errorf("%v should not be active", s)
		}
	}
}

func taskWithState(s State) *Task {
	return &Task{State: s}
}

func TestValidStateTransitions(t *testing.T) {
	allowed := map[State][]State{
		Pending:   {Scheduled, Completed},
		Scheduled: {Scheduled, Running, Failed, Completed},
		Running:   {Running, Completed, Failed, Scheduled},
		Failed:    {Scheduled, Completed},
	}
	for src, destinations := range allowed {
		for _, dst := range destinations {
			if !ValidStateTransition(src, dst) {
				t.Errorf("transition %v -> %v should be valid", src, dst)
			}
		}
	}
	if ValidStateTransition(Completed, Running) {
		t.Error("Completed -> Running should be invalid")
	}
	if ValidStateTransition(Pending, Running) {
		t.Error("Pending -> Running should be invalid")
	}
}
