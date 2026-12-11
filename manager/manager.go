package manager

import (
	"birdman/node"
	"birdman/scheduler"
	"birdman/store"
	"birdman/task"
	"birdman/worker"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/golang-collections/collections/queue"
	"github.com/google/uuid"
)

type Manager struct {
	Pending       queue.Queue
	TaskDb        store.Store
	EventDb       store.Store
	Workers       []string
	WorkerTaskMap map[string][]uuid.UUID
	TaskWorkerMap map[uuid.UUID]string
	LastWorker    int
	WorkerNodes   []*node.Node
	Scheduler     scheduler.Scheduler
}

func New(workers []string, schedulerType string, dbType string) *Manager {
	workerTaskMap := make(map[string][]uuid.UUID)
	taskWorkerMap := make(map[uuid.UUID]string)

	var nodes []*node.Node
	for _, worker := range workers {
		workerTaskMap[worker] = []uuid.UUID{}

		nAPI := fmt.Sprintf("http://%v", worker)
		nodes = append(nodes, node.NewNode(worker, nAPI, "worker"))
	}

	var s scheduler.Scheduler
	switch schedulerType {
	case "greedy":
		s = &scheduler.Greedy{Name: "greedy"}
	case "roundrobin":
		s = &scheduler.RoundRobin{Name: "roundrobin"}
	default:
		s = &scheduler.Epvm{Name: "epvm"}
	}

	m := Manager{
		Pending:       *queue.New(),
		Workers:       workers,
		WorkerTaskMap: workerTaskMap,
		TaskWorkerMap: taskWorkerMap,
		WorkerNodes:   nodes,
		Scheduler:     s,
	}

	var ts store.Store
	var es store.Store
	switch dbType {
	case "memory":
		ts = store.NewInMemoryTaskStore()
		es = store.NewInMemoryTaskEventStore()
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
	default:
		log.Fatalf("unknown datastore type %q (use \"memory\" or \"persistent\")", dbType)
	}

	m.TaskDb = ts
	m.EventDb = es
	return &m
}

func (m *Manager) SelectWorker(t task.Task) (*node.Node, error) {
	candidates := m.Scheduler.SelectCandidateNodes(t, m.WorkerNodes)
	if candidates == nil {
		msg := fmt.Sprintf("No available candidates match resource request for task %v", t.ID)
		err := errors.New(msg)
		return nil, err
	}
	scores := m.Scheduler.Score(t, candidates)
	if scores == nil {
		return nil, fmt.Errorf("no scores returned to task %v", t)
	}
	selectedNode := m.Scheduler.Pick(scores, candidates)
	if selectedNode == nil {
		return nil, fmt.Errorf("no worker selected for task %v", t.ID)
	}

	return selectedNode, nil
}

func (m *Manager) UpdateTasks(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		log.Println("Checking for task updates from workers")
		m.updateTasks()
		log.Println("Task updates completed")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) updateTasks() {
	for _, worker := range m.Workers {
		log.Printf("Checking worker %v for task updates", worker)
		url := fmt.Sprintf("http://%s/tasks", worker)
		resp, err := http.Get(url)
		if err != nil {
			log.Printf("[manager] Error connecting to %v: %v", worker, err)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			log.Printf("[manager] Error fetching tasks from %v: status %d", worker, resp.StatusCode)
			resp.Body.Close()
			continue
		}

		d := json.NewDecoder(resp.Body)
		var tasks []*task.Task
		err = d.Decode(&tasks)
		resp.Body.Close()
		if err != nil {
			log.Printf("[manager] Error unmarshalling tasks: %s", err.Error())
			continue
		}

		for _, t := range tasks {
			log.Printf("[manager] Attempting to update task %v", t.ID)

			result, err := m.TaskDb.Get(t.ID.String())
			if err != nil {
				log.Printf("[manager] %s", err)
				continue
			}
			taskPersisted, ok := result.(*task.Task)
			if !ok {
				log.Printf("cannot convert result %v to task.Task type", result)
				continue
			}

			if taskPersisted.State != t.State {
				taskPersisted.State = t.State
			}

			taskPersisted.StartTime = t.StartTime
			taskPersisted.FinishTime = t.FinishTime
			taskPersisted.ContainerID = t.ContainerID
			taskPersisted.HostPorts = t.HostPorts

			m.TaskDb.Put(taskPersisted.ID.String(), taskPersisted)
		}
	}
}

func (m *Manager) UpdateNodeStats(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		for _, n := range m.WorkerNodes {
			log.Printf("Collecting stats for node %v", n.Name)
			if _, err := n.GetStats(); err != nil {
				log.Printf("error updating node stats: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) DoHealthChecks(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		log.Println("Performing task health check")
		m.doHealthChecks()
		log.Println("Task health checks completed")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) doHealthChecks() {
	tasks := m.GetTasks()
	for _, t := range tasks {
		if t.State == task.Running && t.RestartCount < 3 {
			err := m.checkTaskHealth(*t)
			if err != nil {
				if t.RestartCount < 3 {
					m.restartTask(t)
				}
			}
		} else if t.State == task.Failed && t.RestartCount < 3 {
			m.restartTask(t)
		}
	}
}

func (m *Manager) restartTask(t *task.Task) {
	// Get the worker where the task was running.
	w, ok := m.TaskWorkerMap[t.ID]
	if !ok {
		log.Printf("cannot restart task %s: no worker assigned", t.ID)
		return
	}

	t.State = task.Scheduled
	t.RestartCount++
	if err := m.TaskDb.Put(t.ID.String(), t); err != nil {
		log.Printf("error persisting restarted task %s: %v", t.ID, err)
		return
	}

	te := task.TaskEvent{
		ID:        uuid.New(),
		State:     task.Running,
		Timestamp: time.Now(),
		Task:      *t,
	}
	if err := m.dispatchTaskEvent(w, te); err != nil {
		log.Printf("[manager] error restarting task %s: %v", t.ID, err)
		// TaskWorkerMap still maps the task to w, so SendWork re-dispatches it.
		m.Pending.Enqueue(te)
		return
	}
	log.Printf("[manager] restarted task %s on worker %s", t.ID, w)
}

func getHostPort(ports map[string]string) *string {
	for _, hostPort := range ports {
		// HostPorts values are stored as "host:port" (see worker.updateTasks).
		// The manager only needs the port because it dials the worker's host.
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
	log.Printf("Calling health check for task %s: %s\n", t.ID, t.HealthCheck)

	w := m.TaskWorkerMap[t.ID]
	hostPort := getHostPort(t.HostPorts)
	if hostPort == nil {
		log.Printf("Have not collected task %s host port yet. Skipping.\n", t.ID)
		return nil
	}
	workerHost := w
	if host, _, err := net.SplitHostPort(w); err == nil {
		workerHost = host
	}
	url := fmt.Sprintf("http://%s%s", net.JoinHostPort(workerHost, *hostPort), t.HealthCheck)
	log.Printf("Calling health check for task %s: %s\n", t.ID, url)
	resp, err := http.Get(url)
	if err != nil {
		msg := fmt.Sprintf("[manager] Error connecting to health check %s", url)
		log.Println(msg)
		return errors.New(msg)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("Error health check for task %s did not return 200", t.ID)
		log.Println(msg)
		return errors.New(msg)
	}

	log.Printf("Task %s health check response: %v\n", t.ID, resp.StatusCode)

	return nil
}

func (m *Manager) ProcessTasks(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		log.Println("Processing any tasks in the queue")
		m.SendWork()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) stopTask(worker string, taskID string) {
	client := &http.Client{}
	url := fmt.Sprintf("http://%s/tasks/%s", worker, taskID)
	req, err := http.NewRequest("DELETE", url, nil)
	if err != nil {
		log.Printf("error creating request to delete task %s: %v", taskID, err)
		return
	}

	resp, err := client.Do(req)
	if err != nil {
		log.Printf("error connecting to worker at %s: %v", url, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		log.Printf("error stopping task %s: status %d", taskID, resp.StatusCode)
		return
	}

	log.Printf("task %s has been scheduled to be stopped", taskID)
}

// dispatchTaskEvent posts a task event to a worker and decodes its response.
func (m *Manager) dispatchTaskEvent(workerAddr string, te task.TaskEvent) error {
	data, err := json.Marshal(te)
	if err != nil {
		return fmt.Errorf("marshal task event: %w", err)
	}

	url := fmt.Sprintf("http://%s/tasks", workerAddr)
	resp, err := http.Post(url, "application/json", bytes.NewBuffer(data))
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

	var result task.Task
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode worker response: %w", err)
	}
	return nil
}

func (m *Manager) SendWork() {
	if m.Pending.Len() == 0 {
		log.Println("No work in the queue")
		return
	}

	e := m.Pending.Dequeue()
	te, ok := e.(task.TaskEvent)
	if !ok {
		log.Printf("dequeued item is not a task.TaskEvent: %T", e)
		return
	}
	if err := m.EventDb.Put(te.ID.String(), &te); err != nil {
		log.Printf("error attempting to store task event %s: %s", te.ID.String(), err)
	}
	log.Printf("Pulled %v off pending queue", te)

	// Existing task: handle completed transitions and re-dispatch (restarts).
	if taskWorker, assigned := m.TaskWorkerMap[te.Task.ID]; assigned {
		result, err := m.TaskDb.Get(te.Task.ID.String())
		if err != nil {
			log.Printf("unable to schedule task: %s", err)
			return
		}
		persistedTask, ok := result.(*task.Task)
		if !ok {
			log.Printf("unable to convert task to task.Task type")
			return
		}

		if !task.ValidStateTransition(persistedTask.State, te.State) {
			log.Printf("invalid transition from %v to %v for task %s", persistedTask.State, te.State, te.Task.ID)
			return
		}

		if te.State == task.Completed {
			m.stopTask(taskWorker, te.Task.ID.String())
			return
		}

		if err := m.dispatchTaskEvent(taskWorker, te); err != nil {
			log.Printf("[manager] error re-dispatching task %s: %v", te.Task.ID, err)
			m.Pending.Enqueue(te)
			return
		}
		return
	}

	// New task: select a worker and dispatch it.
	t := te.Task
	w, err := m.SelectWorker(t)
	if err != nil {
		log.Printf("error selecting worker for task %s: %v", t.ID, err)
		// Persist the task so it is visible while it waits and retry next cycle.
		t.State = task.Pending
		if err := m.TaskDb.Put(t.ID.String(), &t); err != nil {
			log.Printf("error persisting pending task %s: %v", t.ID, err)
		}
		m.Pending.Enqueue(te)
		return
	}

	log.Printf("[manager] selected worker %s for task %s", w.Name, t.ID)
	m.WorkerTaskMap[w.Name] = append(m.WorkerTaskMap[w.Name], t.ID)
	m.TaskWorkerMap[t.ID] = w.Name

	t.State = task.Scheduled
	if err := m.TaskDb.Put(t.ID.String(), &t); err != nil {
		log.Printf("error persisting scheduled task %s: %v", t.ID, err)
		delete(m.TaskWorkerMap, t.ID)
		m.Pending.Enqueue(te)
		return
	}

	te.Task.State = task.Scheduled
	if err := m.dispatchTaskEvent(w.Name, te); err != nil {
		log.Printf("[manager] error dispatching task %s: %v", t.ID, err)
		// Roll back the assignment so the event can be rescheduled next cycle.
		delete(m.TaskWorkerMap, t.ID)
		t.State = task.Pending
		if err := m.TaskDb.Put(t.ID.String(), &t); err != nil {
			log.Printf("error persisting pending task %s: %v", t.ID, err)
		}
		m.Pending.Enqueue(te)
		return
	}

	w.TaskCount++
	log.Printf("[manager] received response from worker for task %s", t.ID)
}

func (m *Manager) GetTasks() []*task.Task {
	taskList, err := m.TaskDb.List()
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

func (m *Manager) AddTask(te task.TaskEvent) {
	log.Printf("Add event %v to pending queue", te)
	m.Pending.Enqueue(te)
}
