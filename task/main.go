package task

import "log"

func main() {
	c := Config{
		Name:  "test-container-1",
		Image: "postgres:13",
	}

	d, err := NewDocker(&c)
	if err != nil {
		log.Fatalf("creating docker client: %v", err)
	}
	if err := d.Run().Error; err != nil {
		log.Fatalf("running container: %v", err)
	}
}
