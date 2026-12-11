package manager

import (
	"birdman/node"
	"birdman/scheduler"
	"birdman/store"
	"birdman/task"
	"birdman/worker"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-collections/collections/queue"
	"github.com/google/uuid"
)

func newTestManager(nodes []*node.Node) *Manager {
	return &Manager{
		Pending:       *queue.New(),
		TaskDb:        store.NewInMemoryTaskStore(),
		EventDb:       store.NewInMemoryTaskEventStore(),
		WorkerTaskMap: make(map[string][]uuid.UUID),
		TaskWorkerMap: make(map[uuid.UUID]string),
		WorkerNodes:   nodes,
		Scheduler:     &scheduler.RoundRobin{Name: "roundrobin"},
	}
}

func newTestEvent() task.TaskEvent {
	return task.TaskEvent{
		ID:        uuid.New(),
		State:     task.Scheduled,
		Timestamp: time.Now(),
		Task: task.Task{
			ID:    uuid.New(),
			Name:  "test-task",
			Image: "nginx:latest",
			State: task.Scheduled,
		},
	}
}

func persistedTask(t *testing.T, m *Manager, id uuid.UUID) *task.Task {
	t.Helper()
	stored, err := m.TaskDb.Get(id.String())
	if err != nil {
		t.Fatalf("task %s was not persisted: %v", id, err)
	}
	taskPtr, ok := stored.(*task.Task)
	if !ok {
		t.Fatalf("stored value is %T, want *task.Task", stored)
	}
	return taskPtr
}

func TestManagerLoopsStopOnContextCancellation(t *testing.T) {
	m := newTestManager(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	loops := map[string]func(context.Context){
		"ProcessTasks":    m.ProcessTasks,
		"UpdateTasks":     m.UpdateTasks,
		"DoHealthChecks":  m.DoHealthChecks,
		"UpdateNodeStats": m.UpdateNodeStats,
	}
	for name, loop := range loops {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				loop(ctx)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatalf("%s did not stop on canceled context", name)
			}
		})
	}
}

func TestSendWorkDispatchesToWorker(t *testing.T) {
	var received task.TaskEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/tasks" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decoding request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(received.Task)
	}))
	defer srv.Close()

	workerAddr := strings.TrimPrefix(srv.URL, "http://")
	m := newTestManager([]*node.Node{
		{Name: workerAddr, Api: srv.URL, Memory: 16777216, Disk: 524288000},
	})
	te := newTestEvent()
	m.AddTask(te)

	m.SendWork()

	if m.Pending.Len() != 0 {
		t.Errorf("pending queue length = %d, want 0", m.Pending.Len())
	}
	if received.Task.ID != te.Task.ID {
		t.Errorf("worker received task %s, want %s", received.Task.ID, te.Task.ID)
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Scheduled {
		t.Errorf("persisted state = %v, want Scheduled", got)
	}
	if got := m.TaskWorkerMap[te.Task.ID]; got != workerAddr {
		t.Errorf("TaskWorkerMap[%s] = %q, want %q", te.Task.ID, got, workerAddr)
	}
}

func TestSendWorkRetriesWhenNoWorkerAvailable(t *testing.T) {
	m := newTestManager(nil)
	te := newTestEvent()
	m.AddTask(te)

	m.SendWork()

	if m.Pending.Len() != 1 {
		t.Errorf("pending queue length = %d, want 1 (event should be retried)", m.Pending.Len())
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Pending {
		t.Errorf("persisted state = %v, want Pending", got)
	}
	if len(m.TaskWorkerMap) != 0 {
		t.Errorf("no worker should be assigned, got %v", m.TaskWorkerMap)
	}
}

func TestSendWorkRequeuesOnDispatchFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(worker.ErrResponse{HTTPStatusCode: http.StatusInternalServerError, Message: "boom"})
	}))
	defer srv.Close()

	workerAddr := strings.TrimPrefix(srv.URL, "http://")
	m := newTestManager([]*node.Node{
		{Name: workerAddr, Api: srv.URL, Memory: 16777216, Disk: 524288000},
	})
	te := newTestEvent()
	m.AddTask(te)

	m.SendWork()

	if m.Pending.Len() != 1 {
		t.Errorf("pending queue length = %d, want 1 (event should be retried)", m.Pending.Len())
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Pending {
		t.Errorf("persisted state = %v, want Pending", got)
	}
	if len(m.TaskWorkerMap) != 0 {
		t.Errorf("assignment should be rolled back, got %v", m.TaskWorkerMap)
	}
}

func TestSendWorkRecoversAfterRetry(t *testing.T) {
	var received task.TaskEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decoding request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(received.Task)
	}))
	defer srv.Close()

	m := newTestManager(nil)
	te := newTestEvent()
	m.AddTask(te)

	m.SendWork() // fails: no nodes
	if m.Pending.Len() != 1 {
		t.Fatalf("pending queue length = %d after failed selection, want 1", m.Pending.Len())
	}

	workerAddr := strings.TrimPrefix(srv.URL, "http://")
	m.WorkerNodes = []*node.Node{
		{Name: workerAddr, Api: srv.URL, Memory: 16777216, Disk: 524288000},
	}
	m.SendWork() // succeeds now

	if m.Pending.Len() != 0 {
		t.Errorf("pending queue length = %d after retry, want 0", m.Pending.Len())
	}
	if received.Task.ID != te.Task.ID {
		t.Errorf("worker received task %s, want %s", received.Task.ID, te.Task.ID)
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Scheduled {
		t.Errorf("persisted state = %v, want Scheduled", got)
	}
}

func TestGetHostPort(t *testing.T) {
	tests := []struct {
		name  string
		ports map[string]string
		want  string
	}{
		{name: "ipv4 binding", ports: map[string]string{"80/tcp": "0.0.0.0:32768"}, want: "32768"},
		{name: "ipv6 binding", ports: map[string]string{"80/tcp": "[::]:32768"}, want: "32768"},
		{name: "bare port", ports: map[string]string{"80/tcp": "32768"}, want: "32768"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getHostPort(tt.ports)
			if got == nil {
				t.Fatalf("getHostPort(%v) = nil, want %q", tt.ports, tt.want)
			}
			if *got != tt.want {
				t.Errorf("getHostPort(%v) = %q, want %q", tt.ports, *got, tt.want)
			}
		})
	}

	if got := getHostPort(nil); got != nil {
		t.Errorf("getHostPort(nil) = %q, want nil", *got)
	}
}

func TestCheckTaskHealthUsesWorkerHostAndPort(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("parsing test server address: %v", err)
	}

	for _, hostIP := range []string{"0.0.0.0", "[::]"} {
		t.Run(hostIP, func(t *testing.T) {
			gotPath = ""
			m := newTestManager(nil)
			taskID := uuid.New()
			m.TaskWorkerMap[taskID] = "127.0.0.1:5556"
			taskToCheck := task.Task{
				ID:          taskID,
				HealthCheck: "/health",
				HostPorts:   map[string]string{"80/tcp": hostIP + ":" + port},
			}

			if err := m.checkTaskHealth(taskToCheck); err != nil {
				t.Fatalf("checkTaskHealth returned error: %v", err)
			}
			if gotPath != "/health" {
				t.Errorf("health check path = %q, want /health", gotPath)
			}
		})
	}
}
