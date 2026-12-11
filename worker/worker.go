package worker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/docker/go-connections/nat"
	"github.com/golang-collections/collections/queue"

	"birdman/stats"
	"birdman/store"
	"birdman/task"
)

type Worker struct {
	Name      string
	Queue     queue.Queue
	Db        store.Store
	Stats     *stats.Stats
	TaskCount int
}

func New(name string, taskDbType string) *Worker {
	w := Worker{
		Name:  name,
		Queue: *queue.New(),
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

func (w *Worker) CollectStats(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		log.Println("Collecting stats")
		w.Stats = stats.GetStats()
		w.TaskCount = w.Stats.TaskCount
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) AddTask(t task.Task) {
	w.Queue.Enqueue(t)
}

func (w *Worker) RunTasks(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		if w.Queue.Len() != 0 {
			result := w.runTask()
			if result.Error != nil {
				log.Printf("Error running task: %v", result.Error)
			}
		} else {
			log.Println("No tasks to process currently")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) runTask() task.DockerResult {
	t := w.Queue.Dequeue()
	if t == nil {
		log.Println("[worker] No tasks in the queue")
		return task.DockerResult{Error: nil}
	}

	taskQueued, ok := t.(task.Task)
	if !ok {
		log.Println("[worker] dequeued item is not a task.Task")
		return task.DockerResult{Error: errors.New("invalid task type in queue")}
	}
	fmt.Printf("[worker] Found task in queue: %v:\n", taskQueued)

	err := w.Db.Put(taskQueued.ID.String(), &taskQueued)
	if err != nil {
		msg := fmt.Errorf("error storing task %s: %v", taskQueued.ID.String(), err)
		log.Println(msg)
		return task.DockerResult{Error: msg}
	}

	result, err := w.Db.Get(taskQueued.ID.String())
	if err != nil {
		msg := fmt.Errorf("error getting task %s from database: %v", taskQueued.ID.String(), err)
		log.Println(msg)
		return task.DockerResult{Error: msg}
	}

	persistedPtr, ok := result.(*task.Task)
	if !ok {
		msg := fmt.Errorf("stored value for task %s is not a *task.Task", taskQueued.ID.String())
		log.Println(msg)
		return task.DockerResult{Error: msg}
	}
	taskPersisted := *persistedPtr

	if taskPersisted.State == task.Completed {
		return w.StopTask(taskPersisted)
	}

	var dockerResult task.DockerResult
	if task.ValidStateTransition(taskPersisted.State, taskQueued.State) {
		switch taskQueued.State {
		case task.Scheduled:
			if taskQueued.ContainerID != "" {
				dockerResult = w.StopTask(taskQueued)
				if dockerResult.Error != nil {
					log.Printf("%v\n", dockerResult.Error)
				}
			}
			dockerResult = w.StartTask(taskQueued)
		default:
			fmt.Printf("This is a mistake. taskPersisted: %v, taskQueued: %v\n", taskPersisted, taskQueued)
			dockerResult.Error = errors.New("We should not get here")
		}
	} else {
		err := fmt.Errorf("Invalid transition from %v to %v", taskPersisted.State, taskQueued.State)
		dockerResult.Error = err
		return dockerResult
	}
	return dockerResult
}

func (w *Worker) StartTask(t task.Task) task.DockerResult {
	config := task.NewConfig(&t)
	d, err := task.NewDocker(config)
	if err != nil {
		log.Printf("Err creating docker client for task %v: %v\n", t.ID, err)
		t.State = task.Failed
		w.Db.Put(t.ID.String(), &t)
		return task.DockerResult{Error: err}
	}
	result := d.Run()
	if result.Error != nil {
		log.Printf("Err running task %v: %v\n", t.ID, result.Error)
		t.State = task.Failed
		w.Db.Put(t.ID.String(), &t)
		return result
	}

	t.ContainerID = result.ContainerId
	t.StartTime = time.Now().UTC()
	t.State = task.Running
	w.Db.Put(t.ID.String(), &t)

	return result
}

func (w *Worker) StopTask(t task.Task) task.DockerResult {
	config := task.NewConfig(&t)
	d, err := task.NewDocker(config)
	if err != nil {
		log.Printf("Err creating docker client for task %v: %v\n", t.ID, err)
		return task.DockerResult{Error: err}
	}

	stopResult := d.Stop(t.ContainerID)
	if stopResult.Error != nil {
		log.Printf("%v\n", stopResult.Error)
		return stopResult
	}

	t.FinishTime = time.Now().UTC()
	t.State = task.Completed
	w.Db.Put(t.ID.String(), &t)
	log.Printf("Stopped and removed container %v for task %v\n", t.ContainerID, t.ID)

	return stopResult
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
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		log.Println("Checking status of tasks")
		w.updateTasks()
		log.Println("Task updates completed")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) updateTasks() {
	// for each task in the worker's datastore:
	// 1. call InspectTask method
	// 2. verify task is in running state
	// 3. if task is not in running state, or not running at all, mark task as `failed`
	tasks, err := w.Db.List()
	if err != nil {
		log.Printf("error getting list of tasks: %v", err)
		return
	}
	taskSlice, ok := tasks.([]*task.Task)
	if !ok {
		log.Printf("unexpected task list type %T", tasks)
		return
	}
	for _, t := range taskSlice {
		if t.State == task.Running {
			resp := w.InspectTask(*t)
			if resp.Error != nil {
				log.Printf("Error inspecting task %s: %v", t.ID, resp.Error)
				t.State = task.Failed
				w.Db.Put(t.ID.String(), t)
				continue
			}

			if resp.Container == nil {
				log.Printf("No container for running task %s", t.ID)
				t.State = task.Failed
				w.Db.Put(t.ID.String(), t)
				continue
			}

			if resp.Container.State.Status != "running" {
				log.Printf("Container for task %s in non-running state %s", t.ID, resp.Container.State.Status)
				t.State = task.Failed
				w.Db.Put(t.ID.String(), t)
				continue
			}

			// Task is running; record host port bindings.
			t.HostPorts = hostPortsFromBindings(resp.Container.NetworkSettings.NetworkSettingsBase.Ports)
			w.Db.Put(t.ID.String(), t)
		}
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
