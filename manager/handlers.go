package manager

import (
	"birdman/deployment"
	"birdman/node"
	"birdman/task"
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func writeJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if value != nil {
		if err := json.NewEncoder(w).Encode(value); err != nil {
			log.Printf("error encoding response: %v", err)
		}
	}
}

func writeError(w http.ResponseWriter, status int, format string, args ...interface{}) {
	msg := fmt.Sprintf(format, args...)
	log.Println(msg)
	writeJSON(w, status, ErrResponse{HTTPStatusCode: status, Message: msg})
}

func (a *Api) StartTaskHandler(w http.ResponseWriter, r *http.Request) {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()

	te := task.TaskEvent{}
	if err := d.Decode(&te); err != nil {
		writeError(w, http.StatusBadRequest, "Error unmarshalling body: %v", err)
		return
	}
	te, err := a.Manager.SubmitTask(te)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Error submitting task: %v", err)
		return
	}
	log.Printf("Added task %v", te.Task.ID)
	writeJSON(w, http.StatusCreated, te.Task)
}

func (a *Api) GetTasksHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.Manager.GetTasks())
}

func (a *Api) GetTaskHandler(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	tID, err := uuid.Parse(taskID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid taskID %q: %v", taskID, err)
		return
	}
	stored, err := a.Manager.TaskDb.Get(tID.String())
	if err != nil {
		writeError(w, http.StatusNotFound, "No task with ID %v found", tID)
		return
	}
	writeJSON(w, http.StatusOK, stored)
}

func (a *Api) StopTaskHandler(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	tID, err := uuid.Parse(taskID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid taskID %q: %v", taskID, err)
		return
	}
	if err := a.Manager.StopTask(tID); err != nil {
		writeError(w, http.StatusNotFound, "No task with ID %v found: %v", tID, err)
		return
	}
	log.Printf("Added stop request for task %v", tID)
	w.WriteHeader(http.StatusNoContent)
}

func (a *Api) GetNodesHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.Manager.GetNodes())
}

func (a *Api) HeartbeatHandler(w http.ResponseWriter, r *http.Request) {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	hb := node.Heartbeat{}
	if err := d.Decode(&hb); err != nil {
		writeError(w, http.StatusBadRequest, "Error unmarshalling heartbeat: %v", err)
		return
	}
	if err := a.Manager.RegisterNode(hb); err != nil {
		writeError(w, http.StatusBadRequest, "Error registering node: %v", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Api) CreateDeploymentHandler(w http.ResponseWriter, r *http.Request) {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	dep := deployment.Deployment{}
	if err := d.Decode(&dep); err != nil {
		writeError(w, http.StatusBadRequest, "Error unmarshalling deployment: %v", err)
		return
	}
	if err := a.Manager.SubmitDeployment(&dep); err != nil {
		writeError(w, http.StatusBadRequest, "Error submitting deployment: %v", err)
		return
	}
	view, err := a.Manager.GetDeploymentView(dep.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Error reading deployment: %v", err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (a *Api) GetDeploymentsHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.Manager.GetDeployments())
}

func (a *Api) GetDeploymentHandler(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	view, err := a.Manager.GetDeploymentView(name)
	if err != nil {
		writeError(w, http.StatusNotFound, "No deployment %q found", name)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *Api) DeleteDeploymentHandler(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := a.Manager.DeleteDeployment(name); err != nil {
		writeError(w, http.StatusNotFound, "No deployment %q found: %v", name, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Api) HealthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
