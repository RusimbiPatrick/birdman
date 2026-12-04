package worker

import (
	"context"
	"testing"
	"time"
)

func TestWorkerLoopsStopOnContextCancellation(t *testing.T) {
	w := New("test-worker", "memory")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	loops := map[string]func(context.Context){
		"RunTasks":     w.RunTasks,
		"CollectStats": w.CollectStats,
		"UpdateTasks":  w.UpdateTasks,
	}
	for name, loop := range loops {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				loop(ctx)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatalf("%s did not stop on canceled context", name)
			}
		})
	}
}
