package manager

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"birdman/deployment"
	"birdman/node"
	"birdman/scheduler"
	"birdman/store"
	"birdman/task"

	"github.com/golang-collections/collections/queue"
	"github.com/google/uuid"
)

const (
	mib = int64(1024 * 1024)
	gib = int64(1024 * 1024 * 1024)
)

func newTestManager(nodes []*node.Node) *Manager {
	return &Manager{
		Pending:       queue.New(),
		TaskDb:        store.NewInMemoryTaskStore(),
		EventDb:       store.NewInMemoryTaskEventStore(),
		DeploymentDb:  store.NewInMemoryDeploymentStore(),
		TaskWorkerMap: make(map[uuid.UUID]string),
		WorkerTaskMap: make(map[string][]uuid.UUID),
		WorkerNodes:   nodes,
		Scheduler:     &scheduler.LeastAllocated{Name: "leastallocated"},
		NodeTimeout:   15 * time.Second,
		HTTPClient:    &http.Client{Timeout: 2 * time.Second},
		accounted:     make(map[uuid.UUID]string),
		queued:        make(map[uuid.UUID]bool),
	}
}

func readyNode(name, address string) *node.Node {
	return &node.Node{
		Name:          name,
		Address:       address,
		Ready:         true,
		CPUMilli:      4000,
		MemoryBytes:   4096 * mib,
		DiskBytes:     100 * gib,
		LastHeartbeat: time.Now().UTC(),
	}
}

func newTestEvent() task.TaskEvent {
	return task.TaskEvent{
		ID:        uuid.New(),
		State:     task.Scheduled,
		Timestamp: time.Now(),
		Task: task.Task{
			ID:     uuid.New(),
			Name:   "test-task",
			Image:  "nginx:latest",
			Memory: 64,
			Cpu:    0.25,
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

func workerServer(t *testing.T) (*httptest.Server, *[]task.TaskEvent) {
	t.Helper()
	var received []task.TaskEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/tasks" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var te task.TaskEvent
		if err := json.NewDecoder(r.Body).Decode(&te); err != nil {
			t.Errorf("decoding request: %v", err)
		}
		received = append(received, te)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(te.Task)
	}))
	return srv, &received
}

func TestManagerLoopsStopOnContextCancellation(t *testing.T) {
	m := newTestManager(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	loops := map[string]func(context.Context){
		"Reconcile":      m.Reconcile,
		"ProcessTasks":   m.ProcessTasks,
		"UpdateTasks":    m.UpdateTasks,
		"DoHealthChecks": m.DoHealthChecks,
		"MonitorNodes":   m.MonitorNodes,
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

func TestSubmitTaskDispatchesAndReserves(t *testing.T) {
	srv, received := workerServer(t)
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	n := readyNode(addr, addr)
	m := newTestManager([]*node.Node{n})
	te, err := m.SubmitTask(newTestEvent())
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	m.SendWork()

	if len(*received) != 1 {
		t.Fatalf("worker received %d events, want 1", len(*received))
	}
	if (*received)[0].Task.ID != te.Task.ID {
		t.Errorf("worker received task %s, want %s", (*received)[0].Task.ID, te.Task.ID)
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Scheduled {
		t.Errorf("persisted state = %v, want Scheduled", got)
	}
	if got := m.TaskWorkerMap[te.Task.ID]; got != addr {
		t.Errorf("TaskWorkerMap[%s] = %q, want %q", te.Task.ID, got, addr)
	}
	if n.TaskCount != 1 || n.AllocatedMemoryBytes != 64*mib || n.AllocatedCPUMilli != 250 {
		t.Errorf("node not reserved correctly: %+v", n)
	}
}

func TestDispatchRetriesWhenNoWorkerAvailable(t *testing.T) {
	m := newTestManager(nil)
	te, err := m.SubmitTask(newTestEvent())
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	m.SendWork()

	if m.Pending.Len() != 1 {
		t.Errorf("pending queue length = %d, want 1", m.Pending.Len())
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Pending {
		t.Errorf("persisted state = %v, want Pending", got)
	}
	if len(m.TaskWorkerMap) != 0 {
		t.Errorf("no worker should be assigned, got %v", m.TaskWorkerMap)
	}
}

func TestDispatchRequeuesAndReleasesOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		json.NewEncoder(w).Encode(map[string]string{"message": "boom"})
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	n := readyNode(addr, addr)
	m := newTestManager([]*node.Node{n})
	te, err := m.SubmitTask(newTestEvent())
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	m.SendWork()

	if m.Pending.Len() != 1 {
		t.Errorf("pending queue length = %d, want 1", m.Pending.Len())
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Pending {
		t.Errorf("persisted state = %v, want Pending", got)
	}
	if n.TaskCount != 0 || n.AllocatedMemoryBytes != 0 {
		t.Errorf("reservation was not released: %+v", n)
	}
}

func TestNodeFailureMarksTasksFailedAndReleases(t *testing.T) {
	srv, _ := workerServer(t)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	n := readyNode(addr, addr)
	m := newTestManager([]*node.Node{n})

	te, err := m.SubmitTask(newTestEvent())
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	m.SendWork()
	if n.TaskCount != 1 {
		t.Fatalf("task was not reserved")
	}

	n.LastHeartbeat = time.Now().Add(-time.Minute)
	m.markUnreadyNodes()

	if n.Ready {
		t.Error("node should be NotReady")
	}
	if got := persistedTask(t, m, te.Task.ID).State; got != task.Failed {
		t.Errorf("task state = %v, want Failed", got)
	}
	if n.TaskCount != 0 || n.AllocatedMemoryBytes != 0 {
		t.Errorf("allocations not released: %+v", n)
	}
}

func TestDeploymentReconcileScaleUpScaleDownDelete(t *testing.T) {
	m := newTestManager(nil)
	dep := deployment.New("web", 2, task.Task{Name: "web", Image: "nginx:latest", Memory: 64, Cpu: 0.25})
	if err := m.SubmitDeployment(dep); err != nil {
		t.Fatalf("SubmitDeployment: %v", err)
	}

	tasks := m.GetTasks()
	if len(tasks) != 2 {
		t.Fatalf("got %d replicas, want 2", len(tasks))
	}
	for _, tt := range tasks {
		if tt.OwnerID != "web" || tt.State != task.Pending {
			t.Errorf("unexpected replica: %+v", tt)
		}
	}
	m.ReconcileOnce()
	if got := len(m.GetTasks()); got != 2 {
		t.Errorf("reconcile created duplicates: got %d tasks", got)
	}

	dep.Replicas = 1
	if err := m.SubmitDeployment(dep); err != nil {
		t.Fatalf("scale down: %v", err)
	}
	active := 0
	deleting := 0
	for _, tt := range m.GetTasks() {
		if tt.Active() && !tt.Deleting {
			active++
		}
		if tt.Deleting {
			deleting++
		}
	}
	if active != 1 || deleting != 1 {
		t.Errorf("after scale down: active=%d deleting=%d, want 1 and 1", active, deleting)
	}

	if err := m.DeleteDeployment("web"); err != nil {
		t.Fatalf("DeleteDeployment: %v", err)
	}
	if _, err := m.GetDeployment("web"); err == nil {
		t.Error("deployment should be removed")
	}
}

func TestDeploymentReplacesFailedReplica(t *testing.T) {
	srv, _ := workerServer(t)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	n := readyNode(addr, addr)
	m := newTestManager([]*node.Node{n})

	dep := deployment.New("web", 2, task.Task{Name: "web", Image: "nginx:latest", Memory: 64, Cpu: 0.25})
	if err := m.SubmitDeployment(dep); err != nil {
		t.Fatalf("SubmitDeployment: %v", err)
	}
	m.SendWork()

	tasks := m.GetTasks()
	active := 0
	for _, tt := range tasks {
		if tt.State == task.Scheduled {
			active++
		}
	}
	if active != 2 {
		t.Fatalf("got %d scheduled replicas, want 2", active)
	}

	failed := tasks[0]
	m.applyWorkerTask(&task.Task{ID: failed.ID, State: task.Failed, FinishTime: time.Now().UTC()})
	m.ReconcileOnce()

	tasks = m.GetTasks()
	if len(tasks) != 3 {
		t.Fatalf("got %d tasks after replacement, want 3 (2 active + 1 failed)", len(tasks))
	}
	failedCount, activeCount := 0, 0
	for _, tt := range tasks {
		if tt.State == task.Failed {
			failedCount++
		}
		if tt.Active() && !tt.Deleting {
			activeCount++
		}
	}
	if failedCount != 1 || activeCount != 2 {
		t.Errorf("failed=%d active=%d, want 1 and 2", failedCount, activeCount)
	}
}

func TestRegisterNodeAndHeartbeatTimeout(t *testing.T) {
	m := newTestManager(nil)
	hb := node.Heartbeat{
		Name: "w1", Address: "127.0.0.1:5556",
		CPUMilli: 8000, MemoryBytes: 16 * 1024 * 1024 * 1024, DiskBytes: 100 * 1024 * 1024 * 1024,
		Labels: map[string]string{"zone": "a"},
	}
	if err := m.RegisterNode(hb); err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	nodes := m.GetNodes()
	if len(nodes) != 1 || !nodes[0].Ready || nodes[0].CPUMilli != 8000 {
		t.Fatalf("node registration failed: %+v", nodes)
	}
	m.WorkerNodes[0].LastHeartbeat = time.Now().Add(-time.Minute)
	m.markUnreadyNodes()
	if m.GetNodes()[0].Ready {
		t.Error("node should be NotReady after heartbeat timeout")
	}
}

func TestHealthCheckFailuresMarkTaskFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}

	m := newTestManager(nil)
	id := uuid.New()
	taskToCheck := &task.Task{
		ID: id, Name: "web", Image: "nginx", State: task.Running, Worker: "127.0.0.1:5556",
		HealthCheck: "/health", HostPorts: map[string]string{"80/tcp": "0.0.0.0:" + port},
	}
	m.TaskDb.Put(id.String(), taskToCheck)
	m.TaskWorkerMap[id] = "127.0.0.1:5556"

	m.recordHealthFailure(id, nil)
	if got := persistedTask(t, m, id).State; got != task.Running {
		t.Errorf("state after one failure = %v, want Running", got)
	}
	m.recordHealthFailure(id, nil)
	if got := persistedTask(t, m, id).State; got != task.Failed {
		t.Errorf("state after two failures = %v, want Failed", got)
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
			m.HTTPClient = srv.Client()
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
			if got == nil || *got != tt.want {
				t.Fatalf("getHostPort(%v) = %v, want %q", tt.ports, got, tt.want)
			}
		})
	}
	if got := getHostPort(nil); got != nil {
		t.Errorf("getHostPort(nil) = %q, want nil", *got)
	}
}

func TestStopTaskMissingOnWorkerMarksCompleted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	n := readyNode(addr, addr)
	m := newTestManager([]*node.Node{n})

	running := &task.Task{
		ID: uuid.New(), Name: "gone", Image: "nginx:latest",
		State: task.Running, Worker: addr, CreatedAt: time.Now().UTC(),
	}
	m.TaskDb.Put(running.ID.String(), running)
	m.TaskWorkerMap[running.ID] = addr
	m.WorkerTaskMap[addr] = []uuid.UUID{running.ID}
	n.Reserve(*running)
	m.accounted[running.ID] = addr

	if err := m.StopTask(running.ID); err != nil {
		t.Fatalf("StopTask: %v", err)
	}
	m.SendWork()

	got := persistedTask(t, m, running.ID)
	if got.State != task.Completed {
		t.Errorf("state = %v, want Completed", got.State)
	}
	if got.FinishTime.IsZero() {
		t.Error("FinishTime should be set")
	}
	if n.TaskCount != 0 || n.AllocatedMemoryBytes != 0 {
		t.Errorf("allocation not released: %+v", n)
	}
	if m.Pending.Len() != 0 {
		t.Errorf("stop event should not be requeued, pending=%d", m.Pending.Len())
	}
}

func TestSubmitTaskRecordsCreationTime(t *testing.T) {
	m := newTestManager(nil)
	te, err := m.SubmitTask(newTestEvent())
	if err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	if te.Task.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}
}
