# Birdman

**A first-principles mini-Kubernetes for Docker containers.**

Birdman is a small, readable container orchestrator that implements the core
control-plane ideas behind Kubernetes without the surrounding platform: workers
register themselves, the manager schedules work onto them by available
resources, deployments are reconciled toward a desired replica count, and
failed containers are replaced automatically.

It is deliberately scoped as an MVP. There is no overlay networking, persistent
volume layer, RBAC, or multi-manager HA. What remains is the scheduling and
reconciliation loop, built end to end.

## Features

- **Declarative deployments** — `apply` a replica count and task template; the
  manager reconciles the cluster every 3 seconds.
- **Resource-aware scheduling** — hard filters for readiness, node labels, CPU,
  memory, and disk, followed by one of three scoring policies.
- **Dynamic node registry** — workers register with `POST /nodes/heartbeat` and
  are marked `NotReady` after a missed heartbeat window. No static worker list.
- **Self-healing** — failed replicas are replaced, failed standalone tasks are
  retried up to three times, and unhealthy containers are stopped after two
  consecutive failed health probes.
- **Docker execution** — CPU and memory requests become Docker limits; exposed
  ports are published on the host.
- **CLI and REST API** — apply, inspect, scale, and delete deployments and tasks
  from the command line or over HTTP.
- **Pluggable persistence** — in-memory stores by default, BoltDB for restarts.

## Quick start

Requirements: Go 1.19+ and a running Docker daemon.

```sh
make build
```

Start the manager in one terminal:

```sh
./birdman manager
```

Start two workers in two more terminals. Labels are advertised to the manager
and can be used in `nodeSelector`:

```sh
./birdman worker -n worker-a -p 5556 -l zone=a,disk=ssd
./birdman worker -n worker-b -p 5557 -l zone=b,disk=hdd
```

Apply the example deployment:

```sh
./birdman apply -f examples/deployment.json
```

Watch it reconcile:

```sh
./birdman get deployments
./birdman get tasks
./birdman get nodes
```

`get tasks` prints the published host port for each running replica, for
example `80/tcp->0.0.0.0:32768`. The application is then reachable at that
address:

```sh
curl http://localhost:32768/
```

Scale by editing `replicas` in `examples/deployment.json` and applying it again:

```sh
./birdman apply -f examples/deployment.json
```

Place work only on labeled nodes with the zone example:

```sh
./birdman apply -f examples/deployment-zone-b.json
```

Delete a deployment and stop its containers:

```sh
./birdman delete deployment web
```

Submit and stop a one-off task:

```sh
./birdman run -f examples/task.json
./birdman get tasks
./birdman stop oneshot
```

## How it works

```
                         REST + JSON
  CLI ────────────────────────► Manager
                                  │
                    ┌─────────────┼─────────────┐
                    │             │             │
              scheduler     reconcilers      registry
                    │             │             │
                    └─────────────┼─────────────┘
                                  │
                 task dispatch    │    heartbeat + status polls
                    ┌─────────────┴─────────────┐
                    ▼                           ▼
                Worker A                    Worker B
             (Docker engine)             (Docker engine)
```

### Scheduling

A task is placed in two stages:

1. **Filter** every node to those that are `Ready`, match the task's
   `nodeSelector`, and have enough free CPU, memory, and disk.
2. **Score** the candidates with the configured policy. Lowest score wins:
   - `epvm` (default) — marginal cost using `LIEB^load` across CPU, memory, and
     job count.
   - `leastallocated` (alias `greedy`) — lowest average committed utilization.
   - `roundrobin` — cycle through eligible nodes.

Reservations are committed in memory when a task is scheduled, so two
simultaneous decisions cannot oversubscribe a node. They are released when the
task reaches `Completed` or `Failed`.

### Reconciliation

Deployments are durable desired state. Every 3 seconds the manager compares the
number of active, non-deleting replicas with `spec.replicas`:

- fewer than desired → create replicas from the template;
- more than desired → mark the newest replicas for deletion;
- a failed replica no longer counts as active and is replaced.

Standalone tasks are not owned by a deployment. When one fails, the manager
retries it up to three times.

### Failure detection

| Signal | Detection | Response |
|--------|-----------|----------|
| Worker heartbeat stops | 15s without a heartbeat (configurable) | Node `NotReady`; its active tasks fail and are replaced |
| Container exits or disappears | Worker inspects containers every 10s | Task `Failed`; owning controller replaces it |
| HTTP health probe fails | Two consecutive failures, checked every 30s | Task `Failed`, container stopped, replacement created |

### Resource model

| Resource | Task request | Node capacity | Enforcement |
|----------|--------------|---------------|-------------|
| CPU | cores (`0.25` = 250m) | millicores | Docker `NanoCPUs` |
| Memory | MiB | bytes | Docker memory limit |
| Disk | GiB | bytes | Scheduling only |

## CLI

| Command | Purpose |
|---------|---------|
| `birdman manager` | Start the control plane |
| `birdman worker` | Start a worker and register it |
| `birdman apply -f <file>` | Create or update a deployment |
| `birdman get deployments` | Show desired/current/ready replicas |
| `birdman get tasks` | Show task state, owner, worker, ports, and age |
| `birdman get nodes` | Show readiness, allocations, labels, and capacity |
| `birdman run -f <file>` | Submit a standalone task |
| `birdman stop <name\|id>` | Stop a task and remove its container |
| `birdman delete deployment <name>` | Remove a deployment and its replicas |
| `birdman status` / `birdman node` | Deprecated aliases for `get tasks` / `get nodes` |

See [docs/CLI.md](docs/CLI.md) for flags and examples.

## API

The manager exposes a REST API on `:5555` by default:

- `POST /tasks`, `GET /tasks`, `GET|DELETE /tasks/{id}`
- `POST /nodes/heartbeat`, `GET /nodes`
- `POST /deployments`, `GET /deployments`, `GET|DELETE /deployments/{name}`
- `GET /healthz`

Workers expose `/tasks`, `/tasks/{id}`, and `/stats`. See
[docs/API.md](docs/API.md) for request and response schemas.

## Persistence

By default the manager and workers keep state in memory. Pass `-d persistent`
to use BoltDB:

```sh
./birdman manager -d persistent
./birdman worker -n worker-a -d persistent
```

The manager writes `tasks.db`, `events.db`, and `deployments.db` in its working
directory. On restart it restores deployments, task-to-worker assignments, and
the pending queue; workers re-register through heartbeats. A persistent worker
store also lets a restarted worker re-adopt the containers it was running.

## Testing

```sh
make test     # unit tests
make vet      # go vet
make lint     # both
```

Unit tests cover scheduler filtering and scoring, node capacity accounting and
heartbeats, manager dispatch and reservations, deployment reconciliation,
node-loss recovery, health-check thresholds, and task state transitions. The
manual end-to-end checklist lives in
[docs/DEVELOPMENT.md](docs/DEVELOPMENT.md).

## Project layout

```
.
├── cmd/            # Cobra commands (manager, worker, apply, get, run, stop)
├── deployment/     # Deployment type, validation, and status views
├── docs/           # Architecture, API, CLI, and development docs
├── examples/       # Deployment and task manifests
├── manager/        # Scheduling, reconciliation, health checks, node registry
├── node/           # Node capacity, allocations, labels, heartbeats
├── scheduler/      # Round-robin, least-allocated, and E-PVM policies
├── stats/          # /proc-based memory, disk, CPU, and load metrics
├── store/          # In-memory and BoltDB task/event/deployment stores
├── task/           # Task model, state machine, Docker client wrapper
├── worker/         # Heartbeats, task queue, Docker lifecycle, worker API
└── main.go
```

## Limitations and non-goals

- No overlay network, service discovery, stable virtual IPs, or ingress. Use the
  published host ports.
- No volumes, secrets, config maps, RBAC, or namespaces.
- Disk requests affect placement only; Docker has no per-container disk quota.
- No preemption or eviction when a node's advertised capacity shrinks.
- The manager is a single process; there is no leader election or HA.
- Worker process crashes do not stop their containers. Run workers with
  `-d persistent` if they must recover running containers after a restart;
  otherwise clean up orphaned containers manually.
- Stopping containers uses Docker's default 10-second grace period per
  container, so deleting a large deployment is not instantaneous.

## Acknowledgments

- **Tim Boring** — *Build an Orchestrator from Scratch*, the project's starting
  point and inspiration.
- [Go](https://golang.org/), [Cobra](https://github.com/spf13/cobra),
  [Chi](https://github.com/go-chi/chi),
  [BoltDB](https://github.com/boltdb/bolt), and
  [goprocinfo](https://github.com/c9s/goprocinfo).

## License

MIT License.
