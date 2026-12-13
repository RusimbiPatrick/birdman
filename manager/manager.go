package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"birdman/deployment"
	"birdman/node"
	"birdman/scheduler"
	"birdman/store"
	"birdman/task"
	"birdman/worker"

	"github.com/golang-collections/collections/queue"
	"github.com/google/uuid"
)

const (
	defaultNodeTimeout     = 15 * time.Second
	defaultHTTPTimeout     = 10 * time.Second
	maxTasksPerSend        = 20
	maxRestartsPerTask     = 3
	healthFailureThreshold = 2
)

var errTaskNotFound = errors.New("task not found on worker")

// Manager is the control plane. It owns the desired deployments, the node
// registry, and all scheduling decisions. Worker-facing networking happens
// outside m.mu; everything shared is protected by it.
type Manager struct {
	Pending      *queue.Queue
	TaskDb       store.Store
	EventDb      store.Store
	DeploymentDb store.Store

	WorkerNodes   []*node.Node
	TaskWorkerMap map[uuid.UUID]string
	WorkerTaskMap map[string][]uuid.UUID
	Scheduler     scheduler.Scheduler

	NodeTimeout time.Duration
	HTTPClient  *http.Client

	mu          sync.Mutex
	accounted   map[uuid.UUID]string
	queued      map[uuid.UUID]bool
	reconcileMu sync.Mutex
	startedAt   time.Time
}

func New(schedulerType string, dbType string) *Manager {
	m := &Manager{
		Pending:       queue.New(),
		TaskWorkerMap: make(map[uuid.UUID]string),
		WorkerTaskMap: make(map[string][]uuid.UUID),
		NodeTimeout:   defaultNodeTimeout,
		HTTPClient:    &http.Client{Timeout: defaultHTTPTimeout},
		accounted:     make(map[uuid.UUID]string),
		queued:        make(map[uuid.UUID]bool),
		startedAt:     time.Now().UTC(),
	}

	switch schedulerType {
	case "roundrobin":
		m.Scheduler = &scheduler.RoundRobin{Name: "roundrobin"}
	case "greedy", "leastallocated":
		m.Scheduler = &scheduler.LeastAllocated{Name: "leastallocated"}
	case "epvm", "":
		m.Scheduler = &scheduler.Epvm{Name: "epvm"}
	default:
		log.Fatalf("unknown scheduler %q (use roundrobin, leastallocated, or epvm)", schedulerType)
	}

	var ts, es, ds store.Store
	switch dbType {
	case "memory":
		ts = store.NewInMemoryTaskStore()
		es = store.NewInMemoryTaskEventStore()
		ds = store.NewInMemoryDeploymentStore()
	case "persistent":
		var err error
		ts, err = store.NewTaskStore("tasks.db", 0600, "tasks")
		if err != nil {
			log.Fatalf("unable to create task store: %v", err)
		}
		es, err = store.NewEventStore("events.db", 0600, "events")
		if err != nil {
			log.Fatalf("unable to create task event store: %v", err)
		}
		ds, err = store.NewDeploymentStore("deployments.db", 0600, "deployments")
		if err != nil {
			log.Fatalf("unable to create deployment store: %v", err)
		}
	default:
		log.Fatalf("unknown datastore type %q (use \"memory\" or \"persistent\")", dbType)
	}

	m.TaskDb = ts
	m.EventDb = es
	m.DeploymentDb = ds
	m.restoreAssignments()
	// Tasks persisted as Pending may have been lost with the previous process's
	// in-memory queue. Rebuild the queue from durable state.
	m.requeuePending()
	return m
}

// restoreAssignments rebuilds the task-to-worker view from persisted tasks so
// a restarted manager can still health-check and stop running containers.
func (m *Manager) restoreAssignments() {
	tasks, err := m.taskList()
	if err != nil {
		log.Printf("error restoring task assignments: %v", err)
		return
	}
	for _, t := range tasks {
		if !t.Active() || t.Worker == "" {
			continue
		}
		m.TaskWorkerMap[t.ID] = t.Worker
		m.WorkerTaskMap[t.Worker] = append(m.WorkerTaskMap[t.Worker], t.ID)
	}
}

func (m *Manager) client() *http.Client {
	if m.HTTPClient != nil {
		return m.HTTPClient
	}
	return http.DefaultClient
}

func (m *Manager) timeout() time.Duration {
	if m.NodeTimeout <= 0 {
		return defaultNodeTimeout
	}
	return m.NodeTimeout
}

// RegisterNode upserts a worker from a heartbeat. On first contact it accounts
// for any active tasks that were already assigned to that worker before a
// manager restart.
func (m *Manager) RegisterNode(hb node.Heartbeat) error {
	if strings.TrimSpace(hb.Name) == "" {
		return errors.New("node name is required")
	}
	if strings.TrimSpace(hb.Address) == "" {
		return errors.New("node address is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	n := m.nodeByNameLocked(hb.Name)
	if n == nil {
		n = node.New(hb.Name, hb.Address, hb.Labels)
		m.WorkerNodes = append(m.WorkerNodes, n)
		sort.Slice(m.WorkerNodes, func(i, j int) bool {
			return m.WorkerNodes[i].Name < m.WorkerNodes[j].Name
		})
	}
	wasReady := n.Ready
	n.Heartbeat(hb)
	if !wasReady {
		log.Printf("[manager] node %s is ready (%s)", n.Name, n.Address)
		m.accountNodeTasksLocked(n)
	}
	return nil
}

func (m *Manager) accountNodeTasksLocked(n *node.Node) {
	tasks, err := m.taskList()
	if err != nil {
		log.Printf("error accounting tasks for node %s: %v", n.Name, err)
		return
	}
	for _, t := range tasks {
		if !t.Active() || t.Worker != n.Name || m.accounted[t.ID] != "" {
			continue
		}
		n.Reserve(*t)
		m.accounted[t.ID] = n.Name
		if m.TaskWorkerMap[t.ID] == "" {
			m.TaskWorkerMap[t.ID] = n.Name
			m.WorkerTaskMap[n.Name] = append(m.WorkerTaskMap[n.Name], t.ID)
		}
	}
}

func (m *Manager) nodeByNameLocked(name string) *node.Node {
	for _, n := range m.WorkerNodes {
		if n.Name == name {
			return n
		}
	}
	return nil
}

// GetNodes returns a copy of the node registry for API responses.
func (m *Manager) GetNodes() []*node.Node {
	m.mu.Lock()
	defer m.mu.Unlock()
	nodes := make([]*node.Node, 0, len(m.WorkerNodes))
	for _, n := range m.WorkerNodes {
		nodes = append(nodes, n.Clone())
	}
	return nodes
}

// MonitorNodes marks workers NotReady when their heartbeat expires and fails
// the tasks assigned to them so the controllers can replace them.
func (m *Manager) MonitorNodes(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		m.markUnreadyNodes()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) markUnreadyNodes() {
	m.mu.Lock()
	defer m.mu.Unlock()

	var lost []*node.Node
	for _, n := range m.WorkerNodes {
		if n.Ready && time.Since(n.LastHeartbeat) > m.timeout() {
			n.Ready = false
			log.Printf("[manager] node %s missed its heartbeat and is now NotReady", n.Name)
			lost = append(lost, n)
		}
	}
	for _, n := range lost {
		m.failTasksOnNodeLocked(n)
	}
	if !m.startedAt.IsZero() && time.Since(m.startedAt) > m.timeout() {
		m.failOrphanTasksLocked()
	}
}

// failOrphanTasksLocked fails tasks whose recorded worker never registered
// after a manager restart. Without this, a task on a dead worker would stay
// Running forever because there is no node record to time out.
func (m *Manager) failOrphanTasksLocked() {
	tasks, err := m.taskList()
	if err != nil {
		return
	}
	for _, t := range tasks {
		if !t.Active() || t.Worker == "" {
			continue
		}
		if m.nodeByNameLocked(t.Worker) != nil {
			continue
		}
		t.State = task.Failed
		t.FinishTime = time.Now().UTC()
		if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
			continue
		}
		m.releaseTaskLocked(t)
		log.Printf("[manager] task %s marked Failed: worker %s is not registered", t.ID, t.Worker)
	}
}

func (m *Manager) failTasksOnNodeLocked(n *node.Node) {
	tasks, err := m.taskList()
	if err != nil {
		log.Printf("error listing tasks for lost node %s: %v", n.Name, err)
		return
	}
	for _, t := range tasks {
		if !t.Active() {
			continue
		}
		assigned := m.TaskWorkerMap[t.ID]
		if assigned != n.Name && !(assigned == "" && t.Worker == n.Name) {
			continue
		}
		t.State = task.Failed
		t.FinishTime = time.Now().UTC()
		if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
			log.Printf("error marking task %s failed: %v", t.ID, err)
			continue
		}
		m.releaseTaskLocked(t)
		log.Printf("[manager] task %s marked Failed after node %s was lost", t.ID, n.Name)
	}
}

// SelectWorker returns the best ready node for a task, applying hard filters
// and the configured score function.
func (m *Manager) SelectWorker(t task.Task) (*node.Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.selectWorkerLocked(t)
}

func (m *Manager) selectWorkerLocked(t task.Task) (*node.Node, error) {
	candidates := m.Scheduler.SelectCandidateNodes(t, m.WorkerNodes)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("no ready node can fit task %s", t.ID)
	}
	scores := m.Scheduler.Score(t, candidates)
	selected := m.Scheduler.Pick(scores, candidates)
	if selected == nil {
		return nil, fmt.Errorf("no node selected for task %s", t.ID)
	}
	return selected, nil
}

// UpdateTasks pulls state from workers so the control plane reflects container
// reality. Terminal transitions release the task's reservation.
func (m *Manager) UpdateTasks(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		m.updateTasks()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) updateTasks() {
	m.mu.Lock()
	workers := make([]*node.Node, 0, len(m.WorkerNodes))
	for _, n := range m.WorkerNodes {
		if n.Ready {
			workers = append(workers, n.Clone())
		}
	}
	m.mu.Unlock()

	for _, w := range workers {
		url := fmt.Sprintf("http://%s/tasks", w.Address)
		resp, err := m.client().Get(url)
		if err != nil {
			log.Printf("[manager] error connecting to worker %s: %v", w.Address, err)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			log.Printf("[manager] error fetching tasks from %s: status %d", w.Address, resp.StatusCode)
			resp.Body.Close()
			continue
		}
		var tasks []*task.Task
		err = json.NewDecoder(resp.Body).Decode(&tasks)
		resp.Body.Close()
		if err != nil {
			log.Printf("[manager] error decoding tasks from %s: %v", w.Address, err)
			continue
		}
		for _, t := range tasks {
			m.applyWorkerTask(t)
		}
	}
}

func (m *Manager) applyWorkerTask(remote *task.Task) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.TaskDb.Get(remote.ID.String())
	if err != nil {
		log.Printf("[manager] worker reported unknown task %s", remote.ID)
		return
	}
	persisted, ok := stored.(*task.Task)
	if !ok {
		return
	}
	if persisted.Terminal() {
		return
	}

	persisted.State = remote.State
	persisted.StartTime = remote.StartTime
	persisted.FinishTime = remote.FinishTime
	persisted.ContainerID = remote.ContainerID
	persisted.HostPorts = remote.HostPorts
	if remote.State == task.Running {
		persisted.HealthFailures = 0
	}

	if persisted.State == task.Completed || persisted.State == task.Failed {
		if persisted.FinishTime.IsZero() {
			persisted.FinishTime = time.Now().UTC()
		}
	}
	if err := m.TaskDb.Put(persisted.ID.String(), persisted); err != nil {
		log.Printf("[manager] error persisting task %s: %v", persisted.ID, err)
		return
	}
	if persisted.Terminal() {
		m.releaseTaskLocked(persisted)
	}
}

// DoHealthChecks probes HTTP health endpoints of running tasks. Two
// consecutive failures mark a task Failed; the owning controller replaces it.
func (m *Manager) DoHealthChecks(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		m.doHealthChecks()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) doHealthChecks() {
	for _, t := range m.GetTasks() {
		if t.State != task.Running || t.Deleting || t.HealthCheck == "" {
			continue
		}
		if err := m.checkTaskHealth(*t); err != nil {
			m.recordHealthFailure(t.ID, err)
		} else {
			m.recordHealthSuccess(t.ID)
		}
	}
}

func (m *Manager) recordHealthFailure(id uuid.UUID, checkErr error) {
	m.mu.Lock()

	stored, err := m.TaskDb.Get(id.String())
	if err != nil {
		m.mu.Unlock()
		return
	}
	t, ok := stored.(*task.Task)
	if !ok || t.State != task.Running {
		m.mu.Unlock()
		return
	}
	t.HealthFailures++
	if t.HealthFailures < healthFailureThreshold {
		m.TaskDb.Put(t.ID.String(), t)
		m.mu.Unlock()
		return
	}
	t.State = task.Failed
	t.FinishTime = time.Now().UTC()
	log.Printf("[manager] task %s failed %d health checks (%v)", t.ID, t.HealthFailures, checkErr)
	if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
		log.Printf("[manager] error persisting failed task %s: %v", t.ID, err)
		m.mu.Unlock()
		return
	}
	workerName := m.TaskWorkerMap[t.ID]
	m.releaseTaskLocked(t)
	m.mu.Unlock()

	// The container is unhealthy; stop it so a replacement does not run
	// alongside it. The worker may already be unreachable.
	if workerName != "" {
		if err := m.stopTask(m.workerAddress(workerName), t.ID.String()); err != nil && !errors.Is(err, errTaskNotFound) {
			log.Printf("[manager] failed to stop unhealthy task %s on %s: %v", t.ID, workerName, err)
		}
	}
}

func (m *Manager) recordHealthSuccess(id uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, err := m.TaskDb.Get(id.String())
	if err != nil {
		return
	}
	t, ok := stored.(*task.Task)
	if !ok || t.HealthFailures == 0 {
		return
	}
	t.HealthFailures = 0
	m.TaskDb.Put(t.ID.String(), t)
}

func getHostPort(ports map[string]string) *string {
	keys := make([]string, 0, len(ports))
	for key := range ports {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		hostPort := ports[key]
		_, port, err := net.SplitHostPort(hostPort)
		if err != nil {
			port = hostPort
		}
		if port == "" {
			continue
		}
		return &port
	}
	return nil
}

func (m *Manager) checkTaskHealth(t task.Task) error {
	m.mu.Lock()
	w := m.TaskWorkerMap[t.ID]
	m.mu.Unlock()
	if w == "" {
		w = t.Worker
	}
	if w == "" {
		return fmt.Errorf("task %s has no assigned worker", t.ID)
	}

	hostPort := getHostPort(t.HostPorts)
	if hostPort == nil {
		return nil
	}
	workerAddr := m.workerAddress(w)
	workerHost := workerAddr
	if host, _, err := net.SplitHostPort(workerAddr); err == nil {
		workerHost = host
	}
	path := t.HealthCheck
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	url := fmt.Sprintf("http://%s%s", net.JoinHostPort(workerHost, *hostPort), path)
	resp, err := m.client().Get(url)
	if err != nil {
		return fmt.Errorf("health check %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check %s returned %d", url, resp.StatusCode)
	}
	return nil
}

// ProcessTasks drains pending scheduling events and dispatches them to workers.
func (m *Manager) ProcessTasks(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		m.SendWork()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SendWork processes a bounded batch from the pending queue. Bounding prevents
// a queue of unschedulable tasks from spinning forever in one pass.
func (m *Manager) SendWork() {
	m.mu.Lock()
	count := m.Pending.Len()
	m.mu.Unlock()
	if count > maxTasksPerSend {
		count = maxTasksPerSend
	}
	for i := 0; i < count; i++ {
		if !m.sendOne() {
			return
		}
	}
}

func (m *Manager) sendOne() bool {
	m.mu.Lock()
	if m.Pending.Len() == 0 {
		m.mu.Unlock()
		return false
	}
	e := m.Pending.Dequeue()
	m.mu.Unlock()

	te, ok := e.(task.TaskEvent)
	if !ok {
		log.Printf("dequeued item is not a task.TaskEvent: %T", e)
		return true
	}
	m.mu.Lock()
	delete(m.queued, te.Task.ID)
	m.mu.Unlock()

	if err := m.EventDb.Put(te.ID.String(), &te); err != nil {
		log.Printf("error storing task event %s: %v", te.ID, err)
	}

	if workerName, assigned := m.assignment(te.Task.ID); assigned {
		return m.dispatchAssigned(te, workerName)
	}
	return m.dispatchNew(te)
}

func (m *Manager) assignment(id uuid.UUID) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name, ok := m.TaskWorkerMap[id]
	return name, ok
}

func (m *Manager) dispatchAssigned(te task.TaskEvent, workerName string) bool {
	stored, err := m.TaskDb.Get(te.Task.ID.String())
	if err != nil {
		log.Printf("[manager] unable to schedule task: %v", err)
		return true
	}
	persisted, ok := stored.(*task.Task)
	if !ok {
		log.Printf("[manager] stored task %s has unexpected type", te.Task.ID)
		return true
	}
	if persisted.Terminal() {
		return true
	}

	if te.State == task.Completed {
		if err := m.stopTask(m.workerAddress(workerName), te.Task.ID.String()); err != nil {
			if errors.Is(err, errTaskNotFound) {
				// The worker no longer knows this task (for example after a
				// restart). Treat deletion as successful so the stop event
				// does not retry forever.
				log.Printf("[manager] task %s is already gone from worker %s", te.Task.ID, workerName)
				m.markTaskCompleted(te.Task.ID)
			} else {
				log.Printf("[manager] error stopping task %s: %v", te.Task.ID, err)
				m.enqueue(te)
			}
		}
		return true
	}

	if !task.ValidStateTransition(persisted.State, te.State) {
		log.Printf("[manager] invalid transition from %v to %v for task %s", persisted.State, te.State, te.Task.ID)
		return true
	}
	if err := m.dispatchTaskEvent(m.workerAddress(workerName), te); err != nil {
		log.Printf("[manager] error re-dispatching task %s: %v", te.Task.ID, err)
		m.enqueue(te)
	}
	return true
}

// workerAddress resolves a node name to its advertised API address. Falling
// back to the name keeps compatibility with tests and hand-built node lists.
func (m *Manager) workerAddress(name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n := m.nodeByNameLocked(name); n != nil {
		return n.Address
	}
	return name
}

func (m *Manager) dispatchNew(te task.TaskEvent) bool {
	m.mu.Lock()
	stored, err := m.TaskDb.Get(te.Task.ID.String())
	if err == nil {
		if persisted, ok := stored.(*task.Task); ok {
			if persisted.Terminal() {
				m.mu.Unlock()
				return true
			}
			if persisted.Deleting || te.State == task.Completed {
				persisted.State = task.Completed
				persisted.FinishTime = time.Now().UTC()
				m.TaskDb.Put(persisted.ID.String(), persisted)
				m.mu.Unlock()
				return true
			}
			te.Task = *persisted
		}
	}

	if te.State == task.Completed || te.Task.Deleting {
		te.Task.State = task.Completed
		te.Task.FinishTime = time.Now().UTC()
		m.TaskDb.Put(te.Task.ID.String(), &te.Task)
		m.mu.Unlock()
		return true
	}

	t := te.Task
	selected, err := m.selectWorkerLocked(t)
	if err != nil {
		log.Printf("[manager] error selecting worker for task %s: %v", t.ID, err)
		t.State = task.Pending
		if err := m.TaskDb.Put(t.ID.String(), &t); err != nil {
			log.Printf("[manager] error persisting pending task %s: %v", t.ID, err)
		}
		m.mu.Unlock()
		m.enqueue(te)
		return true
	}

	n := m.nodeByNameLocked(selected.Name)
	if n == nil {
		m.mu.Unlock()
		m.enqueue(te)
		return true
	}
	t.State = task.Scheduled
	t.Worker = n.Name
	t.Deleting = false
	m.reserveTaskLocked(n, &t)
	if err := m.TaskDb.Put(t.ID.String(), &t); err != nil {
		log.Printf("[manager] error persisting scheduled task %s: %v", t.ID, err)
		m.releaseTaskLocked(&t)
		m.mu.Unlock()
		m.enqueue(te)
		return true
	}
	te.Task = t
	te.State = task.Scheduled
	m.mu.Unlock()

	log.Printf("[manager] selected worker %s for task %s", n.Name, t.ID)
	if err := m.dispatchTaskEvent(n.Address, te); err != nil {
		log.Printf("[manager] error dispatching task %s: %v", t.ID, err)
		m.mu.Lock()
		m.releaseTaskLocked(&t)
		t.State = task.Pending
		t.Worker = ""
		m.TaskDb.Put(t.ID.String(), &t)
		m.mu.Unlock()
		m.enqueue(te)
		return true
	}
	return true
}

func (m *Manager) enqueue(te task.TaskEvent) {
	m.mu.Lock()
	m.enqueueLocked(te)
	m.mu.Unlock()
}

func (m *Manager) enqueueLocked(te task.TaskEvent) {
	if te.State != task.Completed {
		if m.queued[te.Task.ID] {
			return
		}
		m.queued[te.Task.ID] = true
	}
	m.Pending.Enqueue(te)
}

func (m *Manager) reserveTaskLocked(n *node.Node, t *task.Task) {
	n.Reserve(*t)
	m.accounted[t.ID] = n.Name
	m.TaskWorkerMap[t.ID] = n.Name
	if !containsUUID(m.WorkerTaskMap[n.Name], t.ID) {
		m.WorkerTaskMap[n.Name] = append(m.WorkerTaskMap[n.Name], t.ID)
	}
}

func (m *Manager) releaseTaskLocked(t *task.Task) {
	if name, ok := m.accounted[t.ID]; ok {
		if n := m.nodeByNameLocked(name); n != nil {
			n.Release(*t)
		}
		delete(m.accounted, t.ID)
	}
	if name, ok := m.TaskWorkerMap[t.ID]; ok {
		ids := m.WorkerTaskMap[name]
		filtered := ids[:0]
		for _, id := range ids {
			if id != t.ID {
				filtered = append(filtered, id)
			}
		}
		m.WorkerTaskMap[name] = filtered
		delete(m.TaskWorkerMap, t.ID)
	}
}

func containsUUID(ids []uuid.UUID, want uuid.UUID) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func (m *Manager) stopTask(workerAddr string, taskID string) error {
	url := fmt.Sprintf("http://%s/tasks/%s", workerAddr, taskID)
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("create delete request: %w", err)
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return fmt.Errorf("connect to worker %s: %w", workerAddr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errTaskNotFound
	}
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("worker %s returned status %d", workerAddr, resp.StatusCode)
	}
	return nil
}

// markTaskCompleted is used when a stop request reached a worker that no
// longer tracks the task. The worker cannot report the terminal transition, so
// the manager records it directly.
func (m *Manager) markTaskCompleted(id uuid.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.TaskDb.Get(id.String())
	if err != nil {
		return
	}
	t, ok := stored.(*task.Task)
	if !ok || t.Terminal() {
		return
	}
	t.State = task.Completed
	t.FinishTime = time.Now().UTC()
	if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
		log.Printf("[manager] error marking task %s completed: %v", id, err)
		return
	}
	m.releaseTaskLocked(t)
}

func (m *Manager) dispatchTaskEvent(workerAddr string, te task.TaskEvent) error {
	data, err := json.Marshal(te)
	if err != nil {
		return fmt.Errorf("marshal task event: %w", err)
	}
	url := fmt.Sprintf("http://%s/tasks", workerAddr)
	resp, err := m.client().Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("post task to worker %s: %w", workerAddr, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		e := worker.ErrResponse{}
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
			return fmt.Errorf("decode worker error response (status %d): %w", resp.StatusCode, err)
		}
		return fmt.Errorf("worker %s rejected task: %s", workerAddr, e.Message)
	}
	// The worker echoes the accepted task; decoding keeps the connection
	// reusable and validates the response body.
	var result task.Task
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode worker response: %w", err)
	}
	return nil
}

// Reconcile drives deployments toward their desired replica count and retries
// failed standalone tasks.
func (m *Manager) Reconcile(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		m.ReconcileOnce()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) ReconcileOnce() {
	m.reconcileMu.Lock()
	defer m.reconcileMu.Unlock()
	m.reconcileDeployments()
	m.reconcileStandalone()
}

func (m *Manager) reconcileDeployments() {
	deployments, err := m.deploymentList()
	if err != nil {
		log.Printf("[manager] error listing deployments: %v", err)
		return
	}
	tasks, err := m.taskList()
	if err != nil {
		log.Printf("[manager] error listing tasks: %v", err)
		return
	}

	owned := make(map[string][]*task.Task)
	for _, t := range tasks {
		if t.OwnerID != "" {
			owned[t.OwnerID] = append(owned[t.OwnerID], t)
		}
	}

	for _, d := range deployments {
		active := make([]*task.Task, 0)
		for _, t := range owned[d.Name] {
			if t.Active() && !t.Deleting {
				active = append(active, t)
			}
		}

		switch {
		case len(active) < d.Replicas:
			m.scaleUp(d, d.Replicas-len(active))
		case len(active) > d.Replicas:
			m.scaleDown(d, active, len(active)-d.Replicas)
		}
	}
}

func (m *Manager) scaleUp(d *deployment.Deployment, count int) {
	for i := 0; i < count; i++ {
		t := m.taskFromDeployment(d)
		if err := m.TaskDb.Put(t.ID.String(), &t); err != nil {
			log.Printf("[manager] error persisting replica for deployment %s: %v", d.Name, err)
			return
		}
		te := task.TaskEvent{
			ID:        uuid.New(),
			State:     task.Scheduled,
			Timestamp: time.Now().UTC(),
			Task:      t,
		}
		m.enqueue(te)
		log.Printf("[manager] deployment %s created replica %s", d.Name, t.Name)
	}
}

func (m *Manager) taskFromDeployment(d *deployment.Deployment) task.Task {
	t := d.Template
	t.ID = uuid.New()
	t.Name = fmt.Sprintf("%s-%s", d.Name, t.ID.String()[:8])
	t.OwnerID = d.Name
	t.State = task.Pending
	t.ContainerID = ""
	t.Worker = ""
	t.CreatedAt = time.Now().UTC()
	t.StartTime = time.Time{}
	t.FinishTime = time.Time{}
	t.HostPorts = nil
	t.RestartCount = 0
	t.HealthFailures = 0
	t.Deleting = false
	t.Labels = copyMap(t.Labels)
	if t.Labels == nil {
		t.Labels = make(map[string]string)
	}
	t.Labels["birdman.io/deployment"] = d.Name
	t.NodeSelector = copyMap(t.NodeSelector)
	t.Env = append([]string(nil), t.Env...)
	t.Command = append([]string(nil), t.Command...)
	return t
}

func (m *Manager) scaleDown(d *deployment.Deployment, active []*task.Task, count int) {
	sort.Slice(active, func(i, j int) bool {
		ri, rj := stateRank(active[i].State), stateRank(active[j].State)
		if ri != rj {
			return ri < rj
		}
		return active[i].StartTime.After(active[j].StartTime)
	})
	for _, t := range active[:count] {
		t.Deleting = true
		if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
			log.Printf("[manager] error marking replica %s for deletion: %v", t.ID, err)
			continue
		}
		te := task.TaskEvent{
			ID:        uuid.New(),
			State:     task.Completed,
			Timestamp: time.Now().UTC(),
			Task:      *t,
		}
		m.enqueue(te)
		log.Printf("[manager] deployment %s is deleting replica %s", d.Name, t.Name)
	}
}

func stateRank(s task.State) int {
	switch s {
	case task.Pending:
		return 0
	case task.Scheduled:
		return 1
	default:
		return 2
	}
}

func (m *Manager) reconcileStandalone() {
	tasks, err := m.taskList()
	if err != nil {
		return
	}
	for _, t := range tasks {
		if t.OwnerID != "" || t.State != task.Failed || t.Deleting {
			continue
		}
		if t.RestartCount >= maxRestartsPerTask {
			continue
		}
		m.mu.Lock()
		alreadyQueued := m.queued[t.ID]
		m.mu.Unlock()
		if alreadyQueued {
			continue
		}

		t.RestartCount++
		t.ContainerID = ""
		t.HostPorts = nil
		t.HealthFailures = 0
		if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
			log.Printf("[manager] error scheduling restart for task %s: %v", t.ID, err)
			continue
		}
		te := task.TaskEvent{
			ID:        uuid.New(),
			State:     task.Scheduled,
			Timestamp: time.Now().UTC(),
			Task:      *t,
		}
		m.enqueue(te)
		log.Printf("[manager] retrying standalone task %s (attempt %d/%d)", t.ID, t.RestartCount, maxRestartsPerTask)
	}
}

func (m *Manager) requeuePending() {
	tasks, err := m.taskList()
	if err != nil {
		return
	}
	for _, t := range tasks {
		if t.State != task.Pending || t.Deleting {
			continue
		}
		m.mu.Lock()
		alreadyQueued := m.queued[t.ID] || m.TaskWorkerMap[t.ID] != ""
		m.mu.Unlock()
		if alreadyQueued {
			continue
		}
		te := task.TaskEvent{
			ID:        uuid.New(),
			State:     task.Scheduled,
			Timestamp: time.Now().UTC(),
			Task:      *t,
		}
		m.enqueue(te)
	}
}

// SubmitTask validates and queues a standalone task.
func (m *Manager) SubmitTask(te task.TaskEvent) (task.TaskEvent, error) {
	now := time.Now().UTC()
	if te.Task.ID == uuid.Nil {
		te.Task.ID = uuid.New()
	}
	if te.ID == uuid.Nil {
		te.ID = uuid.New()
	}
	if strings.TrimSpace(te.Task.Image) == "" {
		return te, errors.New("task image is required")
	}
	if te.Task.Cpu < 0 || te.Task.Memory < 0 || te.Task.Disk < 0 {
		return te, errors.New("resource requests must not be negative")
	}
	if strings.TrimSpace(te.Task.Name) == "" {
		te.Task.Name = fmt.Sprintf("task-%s", te.Task.ID.String()[:8])
	}
	te.Task.State = task.Pending
	te.Task.OwnerID = ""
	te.Task.Worker = ""
	te.Task.ContainerID = ""
	te.Task.HostPorts = nil
	te.Task.Deleting = false
	te.Task.RestartCount = 0
	te.Task.CreatedAt = now
	te.Task.StartTime = time.Time{}
	te.Task.FinishTime = time.Time{}
	te.Timestamp = now
	te.State = task.Scheduled

	if err := m.TaskDb.Put(te.Task.ID.String(), &te.Task); err != nil {
		return te, err
	}
	m.enqueue(te)
	return te, nil
}

// StopTask marks a task for deletion and queues a stop event.
func (m *Manager) StopTask(id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.TaskDb.Get(id.String())
	if err != nil {
		return err
	}
	t, ok := stored.(*task.Task)
	if !ok {
		return fmt.Errorf("stored value for %s is not a task", id)
	}
	if t.Terminal() {
		return nil
	}
	t.Deleting = true
	if err := m.TaskDb.Put(id.String(), t); err != nil {
		return err
	}
	te := task.TaskEvent{
		ID:        uuid.New(),
		State:     task.Completed,
		Timestamp: time.Now().UTC(),
		Task:      *t,
	}
	m.enqueueLocked(te)
	return nil
}

func (m *Manager) GetTasks() []*task.Task {
	tasks, err := m.taskList()
	if err != nil {
		log.Printf("error getting list of tasks: %v", err)
		return nil
	}
	sort.Slice(tasks, func(i, j int) bool {
		return tasks[i].Name < tasks[j].Name
	})
	return tasks
}

func (m *Manager) taskList() ([]*task.Task, error) {
	result, err := m.TaskDb.List()
	if err != nil {
		return nil, err
	}
	tasks, ok := result.([]*task.Task)
	if !ok {
		return nil, fmt.Errorf("unexpected task list type %T", result)
	}
	return tasks, nil
}

// AddTask is kept for callers that already have a validated TaskEvent.
func (m *Manager) AddTask(te task.TaskEvent) {
	if te.Task.ID == uuid.Nil {
		te.Task.ID = uuid.New()
	}
	if te.ID == uuid.Nil {
		te.ID = uuid.New()
	}
	if te.Task.CreatedAt.IsZero() {
		te.Task.CreatedAt = time.Now().UTC()
	}
	te.Task.State = task.Pending
	te.State = task.Scheduled
	te.Timestamp = time.Now().UTC()
	m.TaskDb.Put(te.Task.ID.String(), &te.Task)
	m.enqueue(te)
}

// SubmitDeployment creates or updates a deployment and reconciles immediately.
func (m *Manager) SubmitDeployment(d *deployment.Deployment) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	if existing, err := m.DeploymentDb.Get(d.Name); err == nil {
		if prev, ok := existing.(*deployment.Deployment); ok {
			d.CreatedAt = prev.CreatedAt
		}
	}
	if err := m.DeploymentDb.Put(d.Name, d); err != nil {
		return err
	}
	m.ReconcileOnce()
	return nil
}

func (m *Manager) GetDeployment(name string) (*deployment.Deployment, error) {
	stored, err := m.DeploymentDb.Get(name)
	if err != nil {
		return nil, err
	}
	d, ok := stored.(*deployment.Deployment)
	if !ok {
		return nil, fmt.Errorf("stored value for %s is not a deployment", name)
	}
	return d, nil
}

func (m *Manager) deploymentList() ([]*deployment.Deployment, error) {
	result, err := m.DeploymentDb.List()
	if err != nil {
		return nil, err
	}
	deployments, ok := result.([]*deployment.Deployment)
	if !ok {
		return nil, fmt.Errorf("unexpected deployment list type %T", result)
	}
	sort.Slice(deployments, func(i, j int) bool {
		return deployments[i].Name < deployments[j].Name
	})
	return deployments, nil
}

// GetDeployments returns deployments with live status computed from tasks.
func (m *Manager) GetDeployments() []deployment.View {
	deployments, err := m.deploymentList()
	if err != nil {
		log.Printf("[manager] error listing deployments: %v", err)
		return nil
	}
	tasks, err := m.taskList()
	if err != nil {
		log.Printf("[manager] error listing tasks: %v", err)
		return nil
	}

	views := make([]deployment.View, 0, len(deployments))
	for _, d := range deployments {
		status := deployment.Status{Desired: d.Replicas}
		for _, t := range tasks {
			if t.OwnerID != d.Name || !t.Active() || t.Deleting {
				continue
			}
			status.Current++
			if t.State == task.Running {
				status.Ready++
				status.Available++
			}
		}
		views = append(views, deployment.View{Deployment: *d, Status: status})
	}
	return views
}

func (m *Manager) GetDeploymentView(name string) (*deployment.View, error) {
	d, err := m.GetDeployment(name)
	if err != nil {
		return nil, err
	}
	view := deployment.View{Deployment: *d, Status: deployment.Status{Desired: d.Replicas}}
	for _, t := range m.GetTasks() {
		if t.OwnerID != d.Name || !t.Active() || t.Deleting {
			continue
		}
		view.Status.Current++
		if t.State == task.Running {
			view.Status.Ready++
			view.Status.Available++
		}
	}
	return &view, nil
}

// DeleteDeployment stops all owned tasks and removes the desired state.
func (m *Manager) DeleteDeployment(name string) error {
	if _, err := m.DeploymentDb.Get(name); err != nil {
		return err
	}
	m.mu.Lock()
	tasks, err := m.taskList()
	if err == nil {
		for _, t := range tasks {
			if t.OwnerID != name || !t.Active() || t.Deleting {
				continue
			}
			t.Deleting = true
			m.TaskDb.Put(t.ID.String(), t)
			te := task.TaskEvent{
				ID:        uuid.New(),
				State:     task.Completed,
				Timestamp: time.Now().UTC(),
				Task:      *t,
			}
			m.enqueueLocked(te)
		}
	}
	m.mu.Unlock()

	if deleter, ok := m.DeploymentDb.(interface{ Delete(string) error }); ok {
		return deleter.Delete(name)
	}
	return errors.New("deployment store does not support deletion")
}

func copyMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
