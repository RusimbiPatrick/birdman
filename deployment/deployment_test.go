package deployment

import (
	"strings"
	"testing"
	"time"

	"birdman/task"
)

func validTemplate() task.Task {
	return task.Task{Name: "web", Image: "nginx:latest", Cpu: 0.25, Memory: 64, Disk: 1}
}

func TestValidateAcceptsValidDeployment(t *testing.T) {
	d := New(" Web ", 2, validTemplate())
	if err := d.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if d.Name != "web" {
		t.Errorf("name = %q, want normalized web", d.Name)
	}
}

func TestValidateRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name string
		mod  func(*Deployment)
	}{
		{name: "empty name", mod: func(d *Deployment) { d.Name = "" }},
		{name: "invalid name", mod: func(d *Deployment) { d.Name = "web_app" }},
		{name: "name too long", mod: func(d *Deployment) { d.Name = strings.Repeat("a", 64) }},
		{name: "negative replicas", mod: func(d *Deployment) { d.Replicas = -1 }},
		{name: "too many replicas", mod: func(d *Deployment) { d.Replicas = 101 }},
		{name: "missing image", mod: func(d *Deployment) { d.Template.Image = "" }},
		{name: "negative cpu", mod: func(d *Deployment) { d.Template.Cpu = -1 }},
		{name: "negative memory", mod: func(d *Deployment) { d.Template.Memory = -1 }},
		{name: "negative disk", mod: func(d *Deployment) { d.Template.Disk = -1 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New("web", 1, validTemplate())
			tt.mod(d)
			if err := d.Validate(); err == nil {
				t.Error("Validate returned nil, want error")
			}
		})
	}
}

func TestValidateStripsRuntimeFieldsFromTemplate(t *testing.T) {
	tmpl := validTemplate()
	tmpl.OwnerID = "other"
	tmpl.Worker = "worker-a"
	tmpl.ContainerID = "abc"
	tmpl.State = task.Running
	tmpl.Deleting = true
	tmpl.RestartCount = 7
	tmpl.HealthFailures = 2
	tmpl.CreatedAt = time.Now()
	tmpl.StartTime = time.Now()
	tmpl.FinishTime = time.Now()

	d := New("web", 1, tmpl)
	if err := d.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if d.Template.OwnerID != "" || d.Template.Worker != "" || d.Template.ContainerID != "" {
		t.Error("runtime ownership fields were not cleared")
	}
	if d.Template.State != task.Pending || d.Template.Deleting || d.Template.RestartCount != 0 || d.Template.HealthFailures != 0 {
		t.Error("runtime state fields were not cleared")
	}
	if !d.Template.CreatedAt.IsZero() || !d.Template.StartTime.IsZero() || !d.Template.FinishTime.IsZero() {
		t.Error("timestamps were not cleared")
	}
}

func TestViewIncludesLiveStatus(t *testing.T) {
	d := New("web", 2, validTemplate())
	v := View{Deployment: *d, Status: Status{Desired: 2, Current: 1, Ready: 1, Available: 1}}
	if v.Name != "web" || v.Status.Current != 1 {
		t.Errorf("unexpected view: %+v", v)
	}
}
