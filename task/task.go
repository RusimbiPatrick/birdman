package task

import (
	"context"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"
	"github.com/google/uuid"
	"github.com/moby/moby/pkg/stdcopy"
)

// Task is the unit of execution. It is also the pod-like template used by a
// Deployment. Resource values are requests: CPU is measured in cores, memory
// in MiB, and disk in GiB.
type Task struct {
	ID             uuid.UUID         `json:"id"`
	ContainerID    string            `json:"containerId,omitempty"`
	Name           string            `json:"name"`
	State          State             `json:"state"`
	Image          string            `json:"image"`
	Cpu            float64           `json:"cpu,omitempty"`
	Memory         int64             `json:"memory,omitempty"` // MiB
	Disk           int64             `json:"disk,omitempty"`   // GiB
	ExposedPorts   nat.PortSet       `json:"exposedPorts,omitempty"`
	RestartPolicy  string            `json:"restartPolicy,omitempty"`
	CreatedAt      time.Time         `json:"createdAt,omitempty"`
	StartTime      time.Time         `json:"startTime,omitempty"`
	FinishTime     time.Time         `json:"finishTime,omitempty"`
	HostPorts      map[string]string `json:"hostPorts,omitempty"` // {"80/tcp": "0.0.0.0:32768"}
	RestartCount   int               `json:"restartCount,omitempty"`
	HealthCheck    string            `json:"healthCheck,omitempty"`
	HealthFailures int               `json:"healthFailures,omitempty"`

	// Labels describe the task and are used by node selectors.
	Labels map[string]string `json:"labels,omitempty"`
	// NodeSelector requires matching labels on a candidate node.
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// OwnerID is the Deployment name that owns this task, if any.
	OwnerID string `json:"ownerId,omitempty"`
	// Worker is the last worker the task was assigned to.
	Worker string `json:"worker,omitempty"`
	// Deleting marks a task selected for scale-down or deployment deletion.
	Deleting bool `json:"deleting,omitempty"`

	Env     []string `json:"env,omitempty"`
	Command []string `json:"command,omitempty"`
}

// MemoryBytes converts the task's MiB request to bytes.
func (t *Task) MemoryBytes() int64 {
	if t.Memory <= 0 {
		return 0
	}
	return t.Memory * 1024 * 1024
}

// DiskBytes converts the task's GiB request to bytes.
func (t *Task) DiskBytes() int64 {
	if t.Disk <= 0 {
		return 0
	}
	return t.Disk * 1024 * 1024 * 1024
}

// CpuMilli converts the task's CPU request to millicores.
func (t *Task) CpuMilli() int64 {
	if t.Cpu <= 0 {
		return 0
	}
	return int64(math.Round(t.Cpu * 1000))
}

// Active reports whether the task still needs to be scheduled or run.
func (t *Task) Active() bool {
	return t.State == Pending || t.State == Scheduled || t.State == Running
}

// Terminal reports whether the task is finished.
func (t *Task) Terminal() bool {
	return t.State == Completed || t.State == Failed
}

type TaskEvent struct {
	ID        uuid.UUID `json:"id"`
	State     State     `json:"state"`
	Timestamp time.Time `json:"timestamp"`
	Task      Task      `json:"task"`
}

// Config holds the Docker container configuration for a task.
type Config struct {
	Name          string
	AttachStdin   bool
	AttachStdout  bool
	AttachStderr  bool
	ExposedPorts  nat.PortSet
	Image         string
	Cpu           float64
	Memory        int64 // bytes
	Disk          int64 // bytes; scheduling only, Docker has no quota
	Env           []string
	Cmd           []string
	Labels        map[string]string
	RestartPolicy string
}

func NewConfig(t *Task) *Config {
	return &Config{
		Name:          t.Name,
		ExposedPorts:  t.ExposedPorts,
		Image:         t.Image,
		Cpu:           t.Cpu,
		Memory:        t.MemoryBytes(),
		Disk:          t.DiskBytes(),
		Env:           t.Env,
		Cmd:           t.Command,
		Labels:        t.Labels,
		RestartPolicy: t.RestartPolicy,
	}
}

type Docker struct {
	Client *client.Client
	Config Config
}

func NewDocker(c *Config) (*Docker, error) {
	dc, err := client.NewClientWithOpts(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("creating docker client: %w", err)
	}
	return &Docker{
		Client: dc,
		Config: *c,
	}, nil
}

type DockerResult struct {
	Error       error
	Action      string
	ContainerId string
	Result      string
}

// ContainerState describes the runtime state of a container.
type ContainerState struct {
	Status string
}

// NetworkSettingsBase describes port bindings for a container.
type NetworkSettingsBase struct {
	Ports nat.PortMap
}

// NetworkSettings describes the network settings of a container.
type NetworkSettings struct {
	NetworkSettingsBase NetworkSettingsBase
}

// ContainerInspect is a subset of the docker container inspect output.
type ContainerInspect struct {
	State           ContainerState
	NetworkSettings NetworkSettings
}

// DockerInspectResponse is the result of inspecting a container.
type DockerInspectResponse struct {
	Error     error
	Container *ContainerInspect
}

func (d *Docker) Run() DockerResult {
	ctx := context.Background()
	reader, err := d.Client.ImagePull(ctx, d.Config.Image, types.ImagePullOptions{})
	if err != nil {
		log.Printf("Error pulling image %s: %v\n", d.Config.Image, err)
		return DockerResult{Error: err}
	}
	io.Copy(os.Stdout, reader)
	reader.Close()

	rp := container.RestartPolicy{Name: d.Config.RestartPolicy}

	r := container.Resources{}
	if d.Config.Memory > 0 {
		r.Memory = d.Config.Memory
	}
	if d.Config.Cpu > 0 {
		r.NanoCPUs = int64(d.Config.Cpu * math.Pow(10, 9))
	}

	hc := container.HostConfig{
		RestartPolicy:   rp,
		Resources:       r,
		PublishAllPorts: true,
	}

	config := &container.Config{
		Image:        d.Config.Image,
		Tty:          false,
		Env:          d.Config.Env,
		Cmd:          d.Config.Cmd,
		Labels:       d.Config.Labels,
		ExposedPorts: d.Config.ExposedPorts,
	}

	resp, err := d.Client.ContainerCreate(ctx, config, &hc, nil, nil, d.Config.Name)
	if err != nil {
		log.Printf("Error creating container using image %s: %v\n", d.Config.Image, err)
		return DockerResult{Error: err}
	}

	if err := d.Client.ContainerStart(ctx, resp.ID, types.ContainerStartOptions{}); err != nil {
		log.Printf("Error starting container %s: %v\n", resp.ID, err)
		return DockerResult{Error: err}
	}

	out, err := d.Client.ContainerLogs(ctx, resp.ID, types.ContainerLogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		log.Printf("Error getting logs for container %s: %v\n", resp.ID, err)
		return DockerResult{Error: err}
	}
	stdcopy.StdCopy(os.Stdout, os.Stderr, out)
	out.Close()

	return DockerResult{ContainerId: resp.ID, Action: "start", Result: "success"}
}

func (d *Docker) Stop(id string) DockerResult {
	log.Printf("Attempting to stop container %v", id)
	ctx := context.Background()
	if err := d.Client.ContainerStop(ctx, id, nil); err != nil {
		log.Printf("Error stopping container %s: %v\n", id, err)
		return DockerResult{Error: err}
	}

	if err := d.Client.ContainerRemove(ctx, id, types.ContainerRemoveOptions{
		RemoveVolumes: true,
		RemoveLinks:   false,
		Force:         false,
	}); err != nil {
		log.Printf("Error removing container %s: %v\n", id, err)
		return DockerResult{Error: err}
	}

	return DockerResult{Action: "stop", Result: "success"}
}

func (d *Docker) Inspect(id string) DockerInspectResponse {
	ctx := context.Background()
	containerJSON, err := d.Client.ContainerInspect(ctx, id)
	if err != nil {
		log.Printf("Error inspecting container %s: %v\n", id, err)
		return DockerInspectResponse{Error: err}
	}

	inspect := &ContainerInspect{}
	if containerJSON.State != nil {
		inspect.State.Status = containerJSON.State.Status
	}
	if containerJSON.NetworkSettings != nil {
		inspect.NetworkSettings.NetworkSettingsBase.Ports = containerJSON.NetworkSettings.Ports
	}
	return DockerInspectResponse{Container: inspect}
}
