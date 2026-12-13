package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/errdefs"
	"github.com/docker/go-connections/nat"
	"github.com/golang-collections/collections/queue"

	"birdman/node"
	"birdman/stats"
	"birdman/store"
	"birdman/task"
)

type Worker struct {
	Name       string
	Address    string
	Labels     map[string]string
	ManagerURL string
	Queue      *queue.Queue
	Db         store.Store
	Stats      *stats.Stats
	TaskCount  int

	mu     sync.Mutex
	taskMu sync.Mutex
}

func New(name, address, managerURL string, labels map[string]string, taskDbType string) *Worker {
	w := Worker{
		Name:       name,
		Address:    address,
		Labels:     labels,
		ManagerURL: managerURL,
		Queue:      queue.New(),
	}

	var s store.Store
	var err error
	switch taskDbType {
	case "memory":
		s = store.NewInMemoryTaskStore()
	case "persistent":
		filename := fmt.Sprintf("%s_tasks.db", name)
		s, err = store.NewTaskStore(filename, 0600, "tasks")
	default:
		log.Fatalf("unknown task store type %q (use \"memory\" or \"persistent\")", taskDbType)
	}
	if err != nil {
		log.Fatalf("unable to create new task store: %v", err)
	}
	w.Db = s
	return &w
}

func (w *Worker) GetTasks() []*task.Task {
	taskList, err := w.Db.List()
	if err != nil {
		log.Printf("error getting list of tasks: %v", err)
		return nil
	}
	tasks, ok := taskList.([]*task.Task)
	if !ok {
		log.Printf("unexpected task list type %T", taskList)
		return nil
	}
	return tasks
}

// CollectStats refreshes capacity metrics used by heartbeats.
func (w *Worker) CollectStats(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		w.collectStats()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) collectStats() {
	st := stats.GetStats()
	count := 0
	for _, t := range w.GetTasks() {
		if t.Active() {
			count++
		}
	}
	w.mu.Lock()
	w.Stats = st
	w.TaskCount = count
	w.mu.Unlock()
}

func (w *Worker) currentStats() *stats.Stats {
	w.mu.Lock()
	st := w.Stats
	w.mu.Unlock()
	if st != nil {
		return st
	}
	st = stats.GetStats()
	w.mu.Lock()
	w.Stats = st
	w.mu.Unlock()
	return st
}

// Heartbeat registers this worker with the manager and reports capacity and
// labels every five seconds. The manager marks the node NotReady when
// heartbeats stop.
func (w *Worker) Heartbeat(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		w.sendHeartbeat()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) sendHeartbeat() {
	if w.ManagerURL == "" {
		return
	}
	st := w.currentStats()
	var memoryBytes, diskBytes int64
	if st.MemStats != nil {
		memoryBytes = int64(st.MemTotalKb()) * 1024
	}
	if st.DiskStats != nil {
		diskBytes = int64(st.DiskTotal())
	}
	hb := node.Heartbeat{
		Name:        w.Name,
		Address:     w.Address,
		CPUMilli:    int64(runtime.NumCPU()) * 1000,
		MemoryBytes: memoryBytes,
		DiskBytes:   diskBytes,
		Labels:      w.Labels,
	}
	data, err := json.Marshal(hb)
	if err != nil {
		log.Printf("[worker] error encoding heartbeat: %v", err)
		return
	}
	url := strings.TrimRight(w.ManagerURL, "/") + "/nodes/heartbeat"
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		log.Printf("[worker] error sending heartbeat to %s: %v", url, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		log.Printf("[worker] heartbeat rejected by manager: status %d", resp.StatusCode)
	}
}

func (w *Worker) AddTask(t task.Task) {
	w.mu.Lock()
	w.Queue.Enqueue(t)
	w.mu.Unlock()
}

func (w *Worker) RunTasks(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		for w.queueLen() > 0 {
			select {
			case <-ctx.Done():
				return
			default:
			}
			result := w.runTask()
			if result.Error != nil {
				log.Printf("Error running task: %v", result.Error)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) queueLen() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Queue.Len()
}

func (w *Worker) dequeueTask() *task.Task {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.Queue.Len() == 0 {
		return nil
	}
	t := w.Queue.Dequeue()
	taskQueued, ok := t.(task.Task)
	if !ok {
		log.Printf("[worker] dequeued item is not a task.Task: %T", t)
		return nil
	}
	return &taskQueued
}

func (w *Worker) runTask() task.DockerResult {
	w.taskMu.Lock()
	defer w.taskMu.Unlock()

	taskQueuedPtr := w.dequeueTask()
	if taskQueuedPtr == nil {
		return task.DockerResult{}
	}
	taskQueued := *taskQueuedPtr

	var persisted task.Task
	stored, err := w.Db.Get(taskQueued.ID.String())
	if err != nil {
		// First delivery. Treat the task as Pending so the Scheduled event is a
		// valid transition.
		if taskQueued.State == task.Completed {
			taskQueued.State = task.Completed
			taskQueued.FinishTime = time.Now().UTC()
			w.Db.Put(taskQueued.ID.String(), &taskQueued)
			return task.DockerResult{}
		}
		persisted = taskQueued
		persisted.State = task.Pending
		if err := w.Db.Put(persisted.ID.String(), &persisted); err != nil {
			return task.DockerResult{Error: fmt.Errorf("store task: %w", err)}
		}
	} else {
		ptr, ok := stored.(*task.Task)
		if !ok {
			return task.DockerResult{Error: fmt.Errorf("stored value for task %s is not a *task.Task", taskQueued.ID)}
		}
		persisted = *ptr
	}

	// Manager retries are at-least-once. Do not restart a task that is already
	// running when a duplicate Scheduled event arrives.
	if taskQueued.State == task.Scheduled && persisted.State == task.Running {
		log.Printf("[worker] task %s is already running; ignoring duplicate dispatch", taskQueued.ID)
		return task.DockerResult{}
	}
	if persisted.State == task.Completed {
		return task.DockerResult{}
	}
	if !task.ValidStateTransition(persisted.State, taskQueued.State) {
		return task.DockerResult{Error: fmt.Errorf("invalid transition from %v to %v for task %s", persisted.State, taskQueued.State, taskQueued.ID)}
	}

	switch taskQueued.State {
	case task.Scheduled:
		if persisted.ContainerID != "" {
			if result := w.StopTask(persisted); result.Error != nil {
				log.Printf("[worker] error stopping previous container for %s: %v", taskQueued.ID, result.Error)
			}
		}
		return w.StartTask(taskQueued)
	case task.Completed:
		if taskQueued.ContainerID == "" {
			taskQueued.ContainerID = persisted.ContainerID
		}
		return w.StopTask(taskQueued)
	default:
		return task.DockerResult{Error: fmt.Errorf("unexpected task state %v", taskQueued.State)}
	}
}

func (w *Worker) StartTask(t task.Task) task.DockerResult {
	config := task.NewConfig(&t)
	d, err := task.NewDocker(config)
	if err != nil {
		log.Printf("Err creating docker client for task %v: %v\n", t.ID, err)
		t.State = task.Failed
		t.FinishTime = time.Now().UTC()
		w.Db.Put(t.ID.String(), &t)
		return task.DockerResult{Error: err}
	}
	result := d.Run()
	if result.Error != nil {
		log.Printf("Err running task %v: %v\n", t.ID, result.Error)
		t.State = task.Failed
		t.FinishTime = time.Now().UTC()
		w.Db.Put(t.ID.String(), &t)
		return result
	}

	t.ContainerID = result.ContainerId
	t.StartTime = time.Now().UTC()
	t.State = task.Running
	// Populate published ports immediately so clients do not have to wait for
	// the next inspection cycle before the task is reachable.
	if inspect := d.Inspect(result.ContainerId); inspect.Error == nil && inspect.Container != nil {
		t.HostPorts = hostPortsFromBindings(inspect.Container.NetworkSettings.NetworkSettingsBase.Ports)
	}
	w.Db.Put(t.ID.String(), &t)
	return result
}

func (w *Worker) StopTask(t task.Task) task.DockerResult {
	if t.ContainerID == "" {
		t.State = task.Completed
		t.FinishTime = time.Now().UTC()
		w.Db.Put(t.ID.String(), &t)
		return task.DockerResult{Action: "stop", Result: "success"}
	}
	config := task.NewConfig(&t)
	d, err := task.NewDocker(config)
	if err != nil {
		log.Printf("Err creating docker client for task %v: %v\n", t.ID, err)
		return task.DockerResult{Error: err}
	}

	stopResult := d.Stop(t.ContainerID)
	if stopResult.Error != nil && !errdefs.IsNotFound(stopResult.Error) {
		log.Printf("%v\n", stopResult.Error)
		return stopResult
	}

	t.FinishTime = time.Now().UTC()
	t.State = task.Completed
	w.Db.Put(t.ID.String(), &t)
	log.Printf("Stopped and removed container %v for task %v\n", t.ContainerID, t.ID)
	return task.DockerResult{Action: "stop", Result: "success"}
}

func (w *Worker) InspectTask(t task.Task) task.DockerInspectResponse {
	config := task.NewConfig(&t)
	d, err := task.NewDocker(config)
	if err != nil {
		return task.DockerInspectResponse{Error: err}
	}
	return d.Inspect(t.ContainerID)
}

func (w *Worker) UpdateTasks(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		w.updateTasks()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) updateTasks() {
	w.taskMu.Lock()
	defer w.taskMu.Unlock()

	for _, t := range w.GetTasks() {
		if t.State != task.Running {
			continue
		}
		resp := w.InspectTask(*t)
		if resp.Error != nil {
			log.Printf("Error inspecting task %s: %v", t.ID, resp.Error)
			t.State = task.Failed
			t.FinishTime = time.Now().UTC()
			w.Db.Put(t.ID.String(), t)
			continue
		}
		if resp.Container == nil {
			log.Printf("No container for running task %s", t.ID)
			t.State = task.Failed
			t.FinishTime = time.Now().UTC()
			w.Db.Put(t.ID.String(), t)
			continue
		}
		if resp.Container.State.Status != "running" {
			log.Printf("Container for task %s in non-running state %s", t.ID, resp.Container.State.Status)
			t.State = task.Failed
			t.FinishTime = time.Now().UTC()
			w.Db.Put(t.ID.String(), t)
			continue
		}
		t.HostPorts = hostPortsFromBindings(resp.Container.NetworkSettings.NetworkSettingsBase.Ports)
		w.Db.Put(t.ID.String(), t)
	}
}

// hostPortsFromBindings converts Docker port bindings into the task's
// HostPorts map. Docker publishes both IPv4 (0.0.0.0) and IPv6 (::) bindings,
// so prefer IPv4 to keep the reported address usable by the manager.
func hostPortsFromBindings(ports nat.PortMap) map[string]string {
	hostPorts := make(map[string]string)
	for port, bindings := range ports {
		if len(bindings) == 0 {
			continue
		}
		binding := bindings[0]
		for _, b := range bindings {
			if b.HostIP != "::" {
				binding = b
				break
			}
		}
		hostPorts[string(port)] = net.JoinHostPort(binding.HostIP, binding.HostPort)
	}
	return hostPorts
}
