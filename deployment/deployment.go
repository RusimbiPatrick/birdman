// Package deployment defines a declarative desired state: N replicas of a task
// template. The manager's deployment controller reconciles the cluster toward
// that state.
package deployment

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"birdman/task"
)

var namePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

type Deployment struct {
	Name      string    `json:"name"`
	Replicas  int       `json:"replicas"`
	Template  task.Task `json:"template"`
	CreatedAt time.Time `json:"createdAt"`
}

// Status is computed from owned tasks when a deployment is read.
type Status struct {
	Desired   int `json:"desired"`
	Current   int `json:"current"`
	Ready     int `json:"ready"`
	Available int `json:"available"`
}

type View struct {
	Deployment
	Status Status `json:"status"`
}

func New(name string, replicas int, template task.Task) *Deployment {
	return &Deployment{
		Name:      name,
		Replicas:  replicas,
		Template:  template,
		CreatedAt: time.Now().UTC(),
	}
}

func (d *Deployment) Validate() error {
	d.Name = strings.TrimSpace(strings.ToLower(d.Name))
	if d.Name == "" {
		return errors.New("deployment name is required")
	}
	if !namePattern.MatchString(d.Name) || len(d.Name) > 63 {
		return fmt.Errorf("deployment name %q must be lowercase letters, digits, or hyphens (max 63)", d.Name)
	}
	if d.Replicas < 0 || d.Replicas > 100 {
		return errors.New("replicas must be between 0 and 100")
	}
	if d.Template.Image == "" {
		return errors.New("template.image is required")
	}
	if d.Template.Cpu < 0 || d.Template.Memory < 0 || d.Template.Disk < 0 {
		return errors.New("resource requests must not be negative")
	}
	// Replicas are created by the controller, not submitted by the client.
	d.Template.OwnerID = ""
	d.Template.Worker = ""
	d.Template.ContainerID = ""
	d.Template.HostPorts = nil
	d.Template.State = task.Pending
	d.Template.Deleting = false
	d.Template.RestartCount = 0
	d.Template.HealthFailures = 0
	d.Template.CreatedAt = time.Time{}
	d.Template.StartTime = time.Time{}
	d.Template.FinishTime = time.Time{}
	return nil
}
