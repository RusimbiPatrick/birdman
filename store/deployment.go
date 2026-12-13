package store

import (
	"birdman/deployment"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sync"

	"github.com/boltdb/bolt"
)

type InMemoryDeploymentStore struct {
	mu sync.RWMutex
	Db map[string]*deployment.Deployment
}

func NewInMemoryDeploymentStore() *InMemoryDeploymentStore {
	return &InMemoryDeploymentStore{
		Db: make(map[string]*deployment.Deployment),
	}
}

func (i *InMemoryDeploymentStore) Put(key string, value interface{}) error {
	d, ok := value.(*deployment.Deployment)
	if !ok {
		return fmt.Errorf("value %v is not a *deployment.Deployment", value)
	}
	copy := *d
	i.mu.Lock()
	i.Db[key] = &copy
	i.mu.Unlock()
	return nil
}

func (i *InMemoryDeploymentStore) Get(key string) (interface{}, error) {
	i.mu.RLock()
	d, ok := i.Db[key]
	i.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("deployment %s does not exist", key)
	}
	copy := *d
	return &copy, nil
}

func (i *InMemoryDeploymentStore) List() (interface{}, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	deployments := make([]*deployment.Deployment, 0, len(i.Db))
	for _, d := range i.Db {
		copy := *d
		deployments = append(deployments, &copy)
	}
	return deployments, nil
}

func (i *InMemoryDeploymentStore) Count() (int, error) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return len(i.Db), nil
}

func (i *InMemoryDeploymentStore) Delete(key string) error {
	i.mu.Lock()
	delete(i.Db, key)
	i.mu.Unlock()
	return nil
}

type DeploymentStore struct {
	DbFile   string
	FileMode os.FileMode
	Db       *bolt.DB
	Bucket   string
}

func NewDeploymentStore(file string, mode os.FileMode, bucket string) (*DeploymentStore, error) {
	db, err := bolt.Open(file, mode, nil)
	if err != nil {
		return nil, fmt.Errorf("unable to open %v", file)
	}
	d := DeploymentStore{
		DbFile:   file,
		FileMode: mode,
		Db:       db,
		Bucket:   bucket,
	}
	if err := d.CreateBucket(); err != nil {
		log.Printf("bucket already exists, will use it instead of creating new one")
	}
	return &d, nil
}

func (d *DeploymentStore) Close() {
	d.Db.Close()
}

func (d *DeploymentStore) CreateBucket() error {
	return d.Db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucket([]byte(d.Bucket))
		if err != nil {
			return fmt.Errorf("create bucket %s: %s", d.Bucket, err)
		}
		return nil
	})
}

func (d *DeploymentStore) Count() (int, error) {
	count := 0
	err := d.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(d.Bucket))
		if b == nil {
			return fmt.Errorf("bucket %s not found", d.Bucket)
		}
		return b.ForEach(func(k, v []byte) error {
			count++
			return nil
		})
	})
	return count, err
}

func (d *DeploymentStore) Put(key string, value interface{}) error {
	deploymentValue, ok := value.(*deployment.Deployment)
	if !ok {
		return fmt.Errorf("value %T is not a *deployment.Deployment", value)
	}
	return d.Db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(d.Bucket))
		buf, err := json.Marshal(deploymentValue)
		if err != nil {
			return err
		}
		return b.Put([]byte(key), buf)
	})
}

func (d *DeploymentStore) Get(key string) (interface{}, error) {
	var dep deployment.Deployment
	err := d.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(d.Bucket))
		raw := b.Get([]byte(key))
		if raw == nil {
			return fmt.Errorf("deployment %v not found", key)
		}
		return json.Unmarshal(raw, &dep)
	})
	if err != nil {
		return nil, err
	}
	return &dep, nil
}

func (d *DeploymentStore) List() (interface{}, error) {
	deployments := make([]*deployment.Deployment, 0)
	err := d.Db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(d.Bucket))
		return b.ForEach(func(k, v []byte) error {
			var dep deployment.Deployment
			if err := json.Unmarshal(v, &dep); err != nil {
				return err
			}
			deployments = append(deployments, &dep)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return deployments, nil
}

func (d *DeploymentStore) Delete(key string) error {
	return d.Db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(d.Bucket)).Delete([]byte(key))
	})
}
