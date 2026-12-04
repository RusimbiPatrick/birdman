package worker

import (
	"birdman/stats"
	"birdman/task"
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (a *Api) StartTaskHandler(w http.ResponseWriter, r *http.Request) {
	d := json.NewDecoder(r.Body)

	te := task.TaskEvent{}
	if err := d.Decode(&te); err != nil {
		msg := fmt.Sprintf("Error unmarshalling body: %v", err)
		log.Printf(msg)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(ErrResponse{
			HTTPStatusCode: http.StatusBadRequest,
			Message:        msg,
		})
		return
	}

	a.Worker.AddTask(te.Task)
	log.Printf("[worker] Added task %v", te.Task.ID)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(te.Task)
}

func (a *Api) GetStatsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if a.Worker.Stats != nil {
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(*a.Worker.Stats)
		return
	}

	w.WriteHeader(http.StatusOK)
	st := stats.GetStats()
	json.NewEncoder(w).Encode(st)
}

func (a *Api) GetTasksHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(a.Worker.GetTasks())
}

func (a *Api) InspectTaskHandler(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	if taskID == "" {
		log.Printf("No taskID passed in request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	tID, err := uuid.Parse(taskID)
	if err != nil {
		log.Printf("Invalid taskID %q: %v", taskID, err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	t, err := a.Worker.Db.Get(tID.String())
	if err != nil {
		log.Printf("No task with ID %v found", tID)
		w.WriteHeader(http.StatusNotFound)
		return
	}

	taskPtr, ok := t.(*task.Task)
	if !ok {
		log.Printf("Stored value for %v is not a *task.Task", tID)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	resp := a.Worker.InspectTask(*taskPtr)
	if resp.Error != nil {
		log.Printf("Error inspecting task %v: %v", tID, resp.Error)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(resp.Container)
}

func (a *Api) StopTaskHandler(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	if taskID == "" {
		log.Printf("No taskID passed in request")
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	tID, err := uuid.Parse(taskID)
	if err != nil {
		log.Printf("Invalid taskID %q: %v", taskID, err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	taskToStop, err := a.Worker.Db.Get(tID.String())
	if err != nil {
		log.Printf("No task with ID %v found", tID)
		w.WriteHeader(http.StatusNotFound)
		return
	}

	taskPtr, ok := taskToStop.(*task.Task)
	if !ok {
		log.Printf("Stored value for %v is not a *task.Task", tID)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	// Copy the struct value so we do not mutate the task stored in the datastore.
	taskCopy := *taskPtr
	taskCopy.State = task.Completed
	a.Worker.AddTask(taskCopy)

	log.Printf("Added task %v to stop container %v", taskCopy.ID.String(), taskCopy.ContainerID)
	w.WriteHeader(http.StatusNoContent)
}
