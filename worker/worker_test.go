package worker

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/docker/go-connections/nat"
)

func TestWorkerLoopsStopOnContextCancellation(t *testing.T) {
	w := New("test-worker", "127.0.0.1:5556", "", nil, "memory")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	loops := map[string]func(context.Context){
		"RunTasks":     w.RunTasks,
		"CollectStats": w.CollectStats,
		"UpdateTasks":  w.UpdateTasks,
		"Heartbeat":    w.Heartbeat,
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

func TestHostPortsFromBindingsPrefersIPv4(t *testing.T) {
	tests := []struct {
		name  string
		ports nat.PortMap
		want  map[string]string
	}{
		{
			name: "ipv6 listed first",
			ports: nat.PortMap{
				"80/tcp": {
					{HostIP: "::", HostPort: "32768"},
					{HostIP: "0.0.0.0", HostPort: "32768"},
				},
			},
			want: map[string]string{"80/tcp": "0.0.0.0:32768"},
		},
		{
			name: "ipv6 only",
			ports: nat.PortMap{
				"80/tcp": {
					{HostIP: "::", HostPort: "32768"},
				},
			},
			want: map[string]string{"80/tcp": "[::]:32768"},
		},
		{
			name:  "no bindings",
			ports: nat.PortMap{"80/tcp": {}},
			want:  map[string]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hostPortsFromBindings(tt.ports)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("hostPortsFromBindings(%v) = %v, want %v", tt.ports, got, tt.want)
			}
		})
	}
}
