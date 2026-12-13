# Architecture

Birdman implements the smallest useful version of the Kubernetes control loop:
a manager stores desired state, schedules pods (tasks) onto registered workers
by resource availability, and continuously reconciles reality toward the
declared state.

## Goals

- Declarative deployment reconciliation with self-healing replicas.
- Resource-aware placement across dynamically registered workers.
- Worker liveness through heartbeats and readiness.
- Real Docker container execution with CPU and memory limits.
- A compact, readable codebase with unit tests for the core algorithms.

Non-goals: overlay networking, service discovery, persistent volumes, secrets,
RBAC, namespaces, multi-manager HA, and scheduler preemption.

## Components

```
                ┌──────────────────────────────────────────────┐
   CLI / HTTP   │                  Manager                     │
  ────────────► │                                              │
                │  API ──► pending queue ──► scheduler          │
                │                              │               │
                │  reconcilers ◄── task store   │               │
                │  health checks                │               │
                │  node registry ◄── heartbeats │               │
                └───────────────┬──────────────┴───────────────┘
                                │
                task events     │     GET /tasks (state polls)
                 POST /tasks    │
                    ┌───────────┴───────────┐
                    ▼                       ▼
              ┌───────────┐           ┌───────────┐
              │ Worker A  │           │ Worker B  │
              │  queue    │           │  queue    │
              │  Docker   │           │  Docker   │
              └───────────┘           └───────────┘
```

### Manager (`manager/`)

The control plane owns all desired state and scheduling decisions. It provides:

- a REST API for tasks, deployments, and heartbeats;
- an in-memory pending queue for scheduling events;
- the node registry with capacity and committed allocations;
- deployment and standalone-task reconcilers;
- task-state polling, health checks, and node timeout monitoring;
- task, event, and deployment stores (memory or BoltDB).

### Worker (`worker/`)

The data plane executes containers. It provides:

- a heartbeat loop that advertises API address, labels, and host capacity;
- a task queue and serialized Docker lifecycle;
- container inspection and host-stats loops;
- a worker REST API for delivery, inspection, and stop requests.

### Scheduler (`scheduler/`)

A pure interface with three implementations. The manager owns node allocations;
the scheduler only filters and scores the node slice it is given.

### Deployment (`deployment/`)

Defines `Deployment` (desired replicas and a task template), validation, and the
`View`/`Status` types exposed by the API. Replica tasks are ordinary `Task`
objects with `ownerId` set to the deployment name.

### Node (`node/`)

Defines `Heartbeat`, `Node`, capacity arithmetic (`CanFit`, `Reserve`,
`Release`), label matching, readiness, and cloning for safe API reads.

### Task (`task/`)

Defines the task model, resource conversions, lifecycle states and transition
validation, and the Docker client wrapper (`Run`, `Stop`, `Inspect`).

### Store (`store/`)

`Store` is a `Put`/`Get`/`List`/`Count` interface. Task, event, and deployment
stores each have an in-memory and a BoltDB implementation.

## Scheduling pipeline

For each pending task:

1. **Hard filters.** Keep nodes that are:
   - `Ready` (heartbeat received within the timeout);
   - a match for every entry in the task's `nodeSelector`;
   - able to fit the task's CPU, memory, and disk requests in their remaining
     committed capacity.

   A zero capacity value means that dimension is not accounted for the node,
   which keeps hand-built test nodes simple. Real workers always report
   positive capacity.

2. **Score.** Lowest score wins.
   - **E-PVM** (default): the marginal increase in
     `LIEB^(allocated/capacity)` for CPU and memory, plus a job-count term.
     `LIEB` is the Lieb square-ice constant, as in the original PVM paper.
   - **Least allocated**: average committed utilization across the dimensions
     the node reports.
   - **Round-robin**: rotate through eligible candidates.

3. **Commit.** Under `Manager.mu`, reserve the requests on the node, record the
   task-to-worker assignment, persist the task as `Scheduled`, then POST the
   task event to the worker outside the lock.

If no node fits, the task returns to `Pending` and its event is re-queued. A
bounded batch size prevents unschedulable tasks from spinning in one pass.

## Reconciliation

The deployment controller runs every 3 seconds under `reconcileMu`:

```
for each deployment:
    active = owned tasks that are Active() and not Deleting
    if len(active) < replicas: create (replicas - len(active)) tasks
    if len(active) > replicas: mark the newest excess tasks Deleting
```

New replicas are named `<deployment>-<uuid8>`, receive the deployment labels
plus `birdman.io/deployment=<name>`, and are enqueued for scheduling.

Scale-down ranks candidates by state (`Pending` before `Scheduled` before
`Running`) and then by newest start time, so unfinished and recently created
replicas are removed first.

Deleting a deployment removes desired state, marks active owned tasks
`Deleting`, and queues a stop event for each. Without desired state, the
deployment controller will not recreate them.

Standalone tasks (`ownerId == ""`) that reach `Failed` are retried up to
`maxRestartsPerTask = 3`, with the attempt count persisted before scheduling.

## Failure detection and self-healing

### Node heartbeat timeout

Workers POST a heartbeat every 5 seconds. The manager's monitor loop runs every
5 seconds and marks a node `NotReady` when:

```
now - node.LastHeartbeat > nodeTimeout     // default 15s
```

Every active task assigned to that node is marked `Failed`, its reservation is
released, and the owning controller creates a replacement. If a node
re-registers later, it becomes schedulable again; it does not resurrect its
failed tasks.

### Container exit or disappearance

The worker inspects every running container every 10 seconds. If Docker reports
the container missing or not running, the worker marks the task `Failed`. The
manager adopts that state through its 5-second poll and releases the
reservation.

### HTTP health checks

Every 30 seconds the manager probes `healthCheck` for running, non-deleting
tasks that declare one. The URL uses the worker's host and the task's first
published host port. A success resets the failure count; two consecutive
failures mark the task `Failed`, release it, and send a stop request so the
unhealthy container does not run beside its replacement.

### Idempotency

The manager retries task delivery on transport or non-201 errors, so delivery
is at-least-once. Workers ignore a duplicate `Scheduled` event when the
persisted task is already `Running`. Stop requests are idempotent from the
manager's perspective: a worker `404` is treated as "already gone" and the task
is completed locally instead of retrying forever.

## Task state machine

```
Pending ──► Scheduled ──► Running ──► Completed
   │            │  ▲         │
   │            │  └─────────┘ (restart)
   │            ▼
   └───────► Completed / Failed ──► Scheduled (retry)
```

Allowed transitions:

| From | To |
|------|----|
| `Pending` | `Scheduled`, `Completed` |
| `Scheduled` | `Scheduled`, `Running`, `Failed`, `Completed` |
| `Running` | `Running`, `Completed`, `Failed`, `Scheduled` |
| `Failed` | `Scheduled`, `Completed` |
| `Completed` | — |

`Active()` is `Pending`, `Scheduled`, or `Running`; `Terminal()` is `Completed`
or `Failed`. Reservations are held only while a task is active.

## Concurrency

- `Manager.mu` protects the node registry, pending queue, `queued` set,
  task-to-worker maps, and the allocation ledger. Network calls happen after
  releasing it, except for the scheduling decision itself.
- `Manager.reconcileMu` serializes reconciliation passes, so a slow store
  cannot create duplicate replicas.
- Worker `mu` protects the queue and stats snapshot; `taskMu` serializes task
  lifecycle operations. Container stops therefore run one at a time, which
  keeps Docker state and the worker task store consistent.
- The stores are independently synchronized; BoltDB provides its own
  transactions.
- All long-running loops accept a `context.Context` and return when canceled.
  The CLI installs SIGINT/SIGTERM handlers and shuts the HTTP server down with a
  10-second timeout.

## Persistence and restart recovery

With `-d memory` (default), task, event, and deployment state lives for the
manager process lifetime.

With `-d persistent`, the manager opens BoltDB files in its working directory.
On startup it:

1. restores active task-to-worker assignments from persisted tasks;
2. rebuilds the pending queue from persisted `Pending` tasks;
3. restores deployments, which the reconciler uses to resume scaling;
4. fails active tasks whose worker never re-registers after the node timeout.

Workers with `-d persistent` store their task records in `<name>_tasks.db`.
After a worker restart, its inspection loop re-adopts containers that are still
running and reports them to the manager. With an in-memory worker store, a
restart forgets the association between tasks and running containers; those
containers may need manual cleanup.

## Health endpoints and observability

- Manager `GET /healthz` reports liveness.
- Manager and worker APIs use JSON logs via the standard `log` package.
- `birdman get tasks|deployments|nodes` provides the main cluster view.
- State transitions, scheduling decisions, node readiness changes, replica
  creation/deletion, retries, and health failures are logged.

## Design trade-offs

- **Pull-based state polling** keeps workers simple and avoids a persistent
  event stream; the cost is up to 5 seconds of state lag.
- **In-memory allocation ledger** makes scheduling fast and deterministic.
  Capacity is rebuilt from active tasks when a worker first registers after a
  manager restart.
- **Single manager** avoids consensus and leader election. It is the right
  trade-off for an MVP, but it is a single point of failure.
- **Random host ports** (`PublishAllPorts`) avoid port conflicts between
  replicas on one host. Stable service virtual IPs are out of scope.
- **Disk is scheduling-only** because Docker has no portable per-container disk
  quota in this setup.
