package store

import (
	"birdman/task"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"

	"github.com/boltdb/bolt"
)

type Store interface {
	Put(key string, value interface{}) error
	Get(key string) (interface{}, error)
	List() (interface{}, error)
	Count() (int, error)
}

type InMemoryTaskStore struct {
	mu sync.RWMutex
	Db map[string]*task.Task
}

func NewInMemoryTaskStore() *InMemoryTaskStore {
	return &InMemoryTaskStore{
		Db: make(map[string]*task.Task),
	}
}

func (i *InMemoryTaskStore) Put(key string, value interface{}) error {
	t, ok := value.(*task.Task)
	if !ok {
		return fmt.Errorf("value %v is not a task.Task type", value)
	}
	copy := *t
	i.mu.Lock()
	i.Db[key] = &copy
	i.mu.Unlock()
	return nil
}

func (i *InMemoryTaskStore) Get(key string) (interface{}, error) {
	i.mu.RLock()
	t, ok := i.Db[key]
	i.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("task with key %s does not exist", key)
	}
	copy := *t
	return &copy, nil
}

func (i *InMemoryTaskStore) List() (interface{}, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	tasks := make([]*task.Task, 0, len(i.Db))
	for _, t := range i.Db {
		copy := *t
		tasks = append(tasks, &copy)
	}
	return tasks, nil
}

func (i *InMemoryTaskStore) Count() (int, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return len(i.Db), nil
}

type InMemoryTaskEventStore struct {
	mu sync.RWMutex
	Db map[string]*task.TaskEvent
}

func NewInMemoryTaskEventStore() *InMemoryTaskEventStore {
	return &InMemoryTaskEventStore{
		Db: make(map[string]*task.TaskEvent),
	}
}

func (i *InMemoryTaskEventStore) Put(key string, value interface{}) error {
	e, ok := value.(*task.TaskEvent)
	if !ok {
		return fmt.Errorf("value %v is not a task.TaskEvent type", value)
	}
	copy := *e
	i.mu.Lock()
	i.Db[key] = &copy
	i.mu.Unlock()
	return nil
}

func (i *InMemoryTaskEventStore) Get(key string) (interface{}, error) {
	i.mu.RLock()
	e, ok := i.Db[key]
	i.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("task event with key %s does not exist", key)
	}
	copy := *e
	return &copy, nil
}

func (i *InMemoryTaskEventStore) List() (interface{}, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	events := make([]*task.TaskEvent, 0, len(i.Db))
	for _, e := range i.Db {
		copy := *e
		events = append(events, &copy)
	}
	return events, nil
}

func (i *InMemoryTaskEventStore) Count() (int, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return len(i.Db), nil
}

type TaskStore struct {
	Db       *bolt.DB
	DbFile   string
	FileMode os.FileMode
	Bucket   string
}

func NewTaskStore(file string, mode os.FileMode, bucket string) (*TaskStore, error) {
	db, err := bolt.Open(file, mode, nil)
	if err != nil {
		return nil, fmt.Errorf("unable to open %v", file)
	}
	t := TaskStore{
		DbFile:   file,
		FileMode: mode,
		Db:       db,
		Bucket:   bucket,
	}

	err = t.CreateBucket()
	if err != nil {
		log.Printf("bucket already exists, will use it instead of creating new one")
	}

	return &t, nil

}

func (t *TaskStore) Close() {
	t.Db.Close()
}

func (t *TaskStore) Count() (int, error) {
	taskCount := 0
	err := t.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(t.Bucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", t.Bucket)
		}
		return b.ForEach(func(k, v []byte) error {
			taskCount++
			return nil
		})
	})
	if err != nil {
		return 0, err
	}

	return taskCount, nil
}

func (t *TaskStore) CreateBucket() error {
	return t.Db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucket([]byte(t.Bucket))
		if err != nil {
			return fmt.Errorf("create bucket %s: %s", t.Bucket, err)
		}
		return nil
	})

}

func (t *TaskStore) Put(key string, value interface{}) error {
	taskValue, ok := value.(*task.Task)
	if !ok {
		return fmt.Errorf("value %T is not a *task.Task", value)
	}
	return t.Db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(t.Bucket))

		buf, err := json.Marshal(taskValue)
		if err != nil {
			return err
		}

		err = b.Put([]byte(key), buf)
		if err != nil {
			return err
		}
		return nil
	})
}

func (t *TaskStore) Get(key string) (interface{}, error) {
	var task task.Task
	err := t.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(t.Bucket))
		t := b.Get([]byte(key))
		if t == nil {
			return fmt.Errorf("task %v not found", key)
		}
		err := json.Unmarshal(t, &task)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &task, nil

}

func (t *TaskStore) List() (interface{}, error) {
	tasks := make([]*task.Task, 0)
	err := t.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(t.Bucket))
		b.ForEach(func(k, v []byte) error {
			var task task.Task
			err := json.Unmarshal(v, &task)
			if err != nil {
				return err
			}
			tasks = append(tasks, &task)
			return nil
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	return tasks, nil
}

type EventStore struct {
	DbFile   string
	FileMode os.FileMode
	Db       *bolt.DB
	Bucket   string
}

func NewEventStore(file string, mode os.FileMode, bucket string) (*EventStore, error) {
	db, err := bolt.Open(file, mode, nil)
	if err != nil {
		return nil, fmt.Errorf("unable to open %v", file)
	}
	e := EventStore{
		DbFile:   file,
		FileMode: mode,
		Db:       db,
		Bucket:   bucket,
	}

	err = e.CreateBucket()
	if err != nil {
		log.Printf("bucket already exists, will use it instead of creating new one")
	}

	return &e, nil
}

func (e *EventStore) Close() {
	e.Db.Close()
}

func (e *EventStore) CreateBucket() error {
	return e.Db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucket([]byte(e.Bucket))
		if err != nil {
			return fmt.Errorf("create bucket %s: %s", e.Bucket, err)
		}
		return nil
	})
}
func (e *EventStore) Count() (int, error) {
	eventCount := 0
	err := e.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(e.Bucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", e.Bucket)
		}
		return b.ForEach(func(k, v []byte) error {
			eventCount++
			return nil
		})
	})
	if err != nil {
		return 0, err
	}

	return eventCount, nil
}

func (e *EventStore) Put(key string, value interface{}) error {
	eventValue, ok := value.(*task.TaskEvent)
	if !ok {
		return fmt.Errorf("value %T is not a *task.TaskEvent", value)
	}
	return e.Db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(e.Bucket))

		buf, err := json.Marshal(eventValue)
		if err != nil {
			return err
		}

		err = b.Put([]byte(key), buf)
		if err != nil {
			log.Printf("unable to save item %s", key)
			return err
		}
		return nil
	})
}

func (e *EventStore) Get(key string) (interface{}, error) {
	var event task.TaskEvent
	err := e.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(e.Bucket))
		t := b.Get([]byte(key))
		if t == nil {
			return fmt.Errorf("event %v not found", key)
		}
		err := json.Unmarshal(t, &event)
		if err != nil {
			return err
		}
		return nil
	})

	if err != nil {
		return nil, err
	}
	return &event, nil
}

func (e *EventStore) List() (interface{}, error) {
	events := make([]*task.TaskEvent, 0)
	err := e.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(e.Bucket))
		b.ForEach(func(k, v []byte) error {
			var event task.TaskEvent
			err := json.Unmarshal(v, &event)
			if err != nil {
				return err
			}
			events = append(events, &event)
			return nil
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	return events, nil
}
