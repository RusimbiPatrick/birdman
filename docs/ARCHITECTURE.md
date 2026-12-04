# Architecture

Birdman is a distributed task orchestrator that schedules, executes, and monitors
Docker-based tasks across a cluster of worker nodes. The system follows a
manager/worker topology with a pluggable scheduler.

## High-level components

```
+----------------+      HTTP       +-----------------+      HTTP       +----------------+
|   Client (CLI) | <--------------> |   Manager       | <--------------> |   Worker       |
|  (birdman run) |      API        |  (birdman mgr)  |      API        |  (birdman wrk) |
+----------------+                 +-----------------+                 +----------------+
                                                |                                      |
                                                | stats/health                       | Docker
                                                v                                      v
                                          +-----------+                      +-----------+
                                          |   Store   |                      |  Docker   |
                                          |  (Bolt)   |                      |  Engine   |
                                          +-----------+                      +-----------+
```

### Manager (`birdman/manager`, `birdman/cmd/manager.go`)
The manager is the control plane. It:
- Accepts task submissions via its REST API (`POST /tasks`).
- Queues incoming `TaskEvent`s in an in-memory pending queue.
- Selects a suitable worker node using the configured scheduler.
- Persists tasks and events to the store (in-memory or BoltDB).
- Periodically polls workers for task status updates (`UpdateTasks`).
- Runs health checks on running tasks and restarts failed ones (`DoHealthChecks`).
- Collects node statistics (`UpdateNodeStats`).

### Worker (`birdman/worker`, `birdman/cmd/worker.go`)
The worker is the data plane. It:
- Exposes a REST API for the manager to submit and inspect tasks.
- Runs a task loop (`RunTasks`) that pulls queued tasks and executes them via Docker.
- Collects system statistics (`CollectStats`) every 15 seconds.
- Monitors running containers and marks failed tasks (`UpdateTasks`).

### Scheduler (`birdman/scheduler`)
Pluggable interface that selects candidate nodes, scores them, and picks the best:
- `RoundRobin` — rotates through nodes evenly.
- `Greedy` — picks the node with the lowest CPU load.
- `Epvm` — Enhanced PVM marginal-cost algorithm considering memory and CPU.

### Store (`birdman/store`)
Storage abstraction backed by BoltDB with an in-memory fallback:
- `TaskStore` — persists `task.Task` objects.
- `EventStore` — persists `task.TaskEvent` objects.
- `InMemoryTaskStore` / `InMemoryTaskEventStore` — map-based stores for tests.

### Task (`birdman/task`)
Defines the `Task` struct, its lifecycle states (`Pending`, `Scheduled`,
`Running`, `Completed`, `Failed`), state-transition validation, and the Docker
client wrapper (`Docker.Run`, `Docker.Stop`, `Docker.Inspect`).

### Stats (`birdman/stats`)
Reads `/proc` stats via `goprocinfo` and exposes memory, disk, CPU, and load
metrics.

## Data flow: submitting a task

1. User runs `birdman run -f task.json`, which POSTs the task JSON to the
   manager's `/tasks` endpoint.
2. The manager wraps it in a `TaskEvent`, stores the event, and enqueues it.
3. `SendWork` dequeues the event, calls `SelectWorker` to pick a node, persists
   the task as `Scheduled`, and POSTs it to the worker's `/tasks` endpoint.
4. The worker enqueues the task; `RunTasks` dequeues it, persists it, and calls
   `Docker.Run` to start the container.
5. The manager periodically polls `/tasks` on each worker and reconciles state
   in its store.

## Concurrency model

Long-running loops (`ProcessTasks`, `UpdateTasks`, `DoHealthChecks`,
`UpdateNodeStats`, `RunTasks`, `CollectStats`) run as goroutines launched from
the CLI command. Each takes a `context.Context` and uses a ticker; when the
context is canceled the loop returns on its next select, so shutdown is
cooperative. Both CLI commands install a signal handler for SIGINT/SIGTERM,
cancel the context, and call `Api.Shutdown(ctx)` with a 10-second timeout.

HTTP servers set `ReadHeaderTimeout`, `WriteTimeout` and `IdleTimeout` to limit
slow-client exposure.

## Error handling conventions

- Errors are checked immediately; discarded errors (`_`) were removed during
  the refactor.
- HTTP client errors surface via `log.Fatalf` in CLI commands.
- Type assertions use the two-form (`value, ok := x.(T)`) to avoid panics.
- Docker client creation errors are propagated rather than ignored.
