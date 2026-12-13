# REST API Reference

Birdman exposes two HTTP APIs:

- **Manager** (`:5555`) — desired state, scheduling, and cluster views. Clients
  submit work here.
- **Worker** (`:5556+`) — task delivery, container inspection, and stats. The
  manager calls these endpoints; they are not normally used directly.

All request and response bodies are JSON. Unknown JSON fields are rejected by
the manager's `POST` handlers, which catches typos in manifests.

## Manager API

### `GET /healthz`

Liveness probe for the manager.

```json
{"status":"ok"}
```

### `POST /tasks`

Submit a standalone task. The manager assigns IDs when omitted, normalizes the
task to `Pending`, persists it, and dispatches it asynchronously.

```json
{
  "id": "00000000-0000-0000-0000-000000000001",
  "state": 0,
  "timestamp": "2026-01-01T00:00:00Z",
  "task": {
    "id": "00000000-0000-0000-0000-000000000001",
    "name": "oneshot",
    "image": "strm/helloworld-http",
    "cpu": 0.1,
    "memory": 32,
    "disk": 1,
    "exposedPorts": {"80/tcp": {}},
    "healthCheck": "/"
  }
}
```

Only `task.image` is required. The outer event `id`, `state`, and `timestamp`
are optional for normal clients.

**Response** — `201 Created` with the created `Task`. Scheduling happens on the
manager's next dispatch cycle; inspect `GET /tasks/{id}` for progress.

| Status | Meaning |
|--------|---------|
| `201` | Task accepted |
| `400` | Malformed JSON, unknown field, missing image, or negative request |

### `GET /tasks`

Return every task known to the manager, including terminal tasks.

**Response** — `200 OK`, array of `Task`.

### `GET /tasks/{taskID}`

Return one task by UUID.

| Status | Meaning |
|--------|---------|
| `200` | Task found |
| `400` | Invalid UUID |
| `404` | Task not found |

### `DELETE /tasks/{taskID}`

Request a graceful stop. The manager marks the task deleting, queues a stop
event, and calls the assigned worker. Containers receive Docker's default
10-second stop grace period.

| Status | Meaning |
|--------|---------|
| `204` | Stop queued (also returned for already-terminal tasks) |
| `400` | Invalid UUID |
| `404` | Task not found |

### `POST /nodes/heartbeat`

Upsert a worker from a heartbeat. Workers send this every 5 seconds. A node
becomes eligible for scheduling on its first heartbeat and is marked
`NotReady` after the manager's `--node-timeout` (default 15s) without one.

```json
{
  "name": "worker-a",
  "address": "127.0.0.1:5556",
  "cpuMilli": 8000,
  "memoryBytes": 16777216000,
  "diskBytes": 107374182400,
  "labels": {"zone": "a", "disk": "ssd"}
}
```

`address` must be reachable by the manager. `labels` replaces the node's label
set on each heartbeat.

**Response** — `204 No Content`. `400` for a missing name/address or malformed
JSON.

### `GET /nodes`

Return the node registry, including allocated resources and readiness.

**Response** — `200 OK`, array of `Node`.

### `POST /deployments`

Create or update a deployment and reconcile immediately.

```json
{
  "name": "web",
  "replicas": 2,
  "template": {
    "name": "web",
    "image": "strm/helloworld-http",
    "cpu": 0.25,
    "memory": 64,
    "disk": 1,
    "exposedPorts": {"80/tcp": {}},
    "healthCheck": "/",
    "labels": {"app": "web"},
    "nodeSelector": {"zone": "a"}
  }
}
```

Validation rules:

- `name`: lowercase letters, digits, and hyphens; max 63 characters.
- `replicas`: 0–100.
- `template.image`: required.
- Requests: non-negative.

Submitting the same name updates desired state. Existing replicas are kept when
possible; scale-down removes the newest eligible replicas.

**Response** — `201 Created` with a deployment `View`. `400` for validation
errors.

### `GET /deployments`

Return all deployments with live status.

**Response** — `200 OK`, array of deployment `View`.

### `GET /deployments/{name}`

Return one deployment and its live status. `404` if it does not exist.

### `DELETE /deployments/{name}`

Delete desired state and queue stops for all active owned replicas. The
deployment disappears from listings immediately; containers stop as workers
process the events.

**Response** — `204 No Content`; `404` if the deployment does not exist.

## Worker API

### `POST /tasks`

Enqueue a delivered task. The manager sends a `TaskEvent`; the worker consumes
its `task` field. Duplicate deliveries are idempotent while a task is already
running.

**Response** — `201 Created` with the accepted `Task`; `400` for malformed JSON.

### `GET /tasks`

Return tasks stored on this worker.

**Response** — `200 OK`, array of `Task`.

### `GET /tasks/{taskID}`

Inspect the Docker container for a task.

| Status | Meaning |
|--------|---------|
| `200` | Container inspect result |
| `400` | Invalid task ID |
| `404` | Unknown task |
| `500` | Docker inspect failed |

### `DELETE /tasks/{taskID}`

Stop and remove the task's container. This endpoint is the target of the
manager's stop events.

| Status | Meaning |
|--------|---------|
| `204` | Stop queued |
| `400` | Invalid task ID |
| `404` | Unknown task |

### `GET /stats`

Return `/proc`-derived host statistics and the worker's active task count.

**Response** — `200 OK` with `Stats` from `goprocinfo`; the top-level
`TaskCount` field is Birdman's addition.

## Shared types

### `Task`

| Field | Type | Description |
|-------|------|-------------|
| `id` | UUID string | Task identifier |
| `containerId` | string | Docker container ID once started |
| `name` | string | Task/deployment replica name |
| `state` | integer | `0` Pending, `1` Scheduled, `2` Running, `3` Completed, `4` Failed |
| `image` | string | Docker image |
| `cpu` | number | CPU request in cores (`0.25` = 250m) |
| `memory` | integer | Memory request in MiB |
| `disk` | integer | Disk request in GiB (scheduling only) |
| `exposedPorts` | object | Docker port set, e.g. `{"80/tcp": {}}` |
| `restartPolicy` | string | Docker restart policy name |
| `createdAt` | RFC3339 | When the manager accepted the task |
| `startTime` | RFC3339 | When the container started |
| `finishTime` | RFC3339 | When the task reached a terminal state |
| `hostPorts` | object | Published bindings, e.g. `{"80/tcp":"0.0.0.0:32768"}` |
| `restartCount` | integer | Standalone retry attempts |
| `healthCheck` | string | HTTP path probed on the published port |
| `healthFailures` | integer | Consecutive failed probes |
| `labels` | object | Task labels (deployment labels included) |
| `nodeSelector` | object | Required node labels |
| `ownerId` | string | Owning deployment, empty for standalone tasks |
| `worker` | string | Assigned worker name |
| `deleting` | boolean | Selected for scale-down or deletion |
| `env` | array | Container environment variables |
| `command` | array | Container command override |

Resource accounting: the manager converts CPU to millicores and memory/disk to
bytes for scheduling, and passes CPU and memory to Docker as limits.

### `Node`

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Worker name |
| `address` | string | Worker API `host:port` |
| `labels` | object | Advertised labels |
| `ready` | boolean | Heartbeat received within the timeout |
| `lastHeartbeat` | RFC3339 | Manager receive time |
| `cpuMilli` | integer | Total CPU capacity (millicores) |
| `memoryBytes` | integer | Total memory capacity |
| `diskBytes` | integer | Total disk capacity |
| `allocatedCpuMilli` | integer | Committed CPU |
| `allocatedMemoryBytes` | integer | Committed memory |
| `allocatedDiskBytes` | integer | Committed disk |
| `taskCount` | integer | Active tasks committed to this node |

### `Deployment`

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Deployment name |
| `replicas` | integer | Desired replica count |
| `template` | `Task` | Replica template |
| `createdAt` | RFC3339 | First creation time |
| `status.desired` | integer | Desired replicas |
| `status.current` | integer | Active, non-deleting replicas |
| `status.ready` | integer | Replicas in `Running` |
| `status.available` | integer | Currently identical to `ready` |

### `TaskEvent`

The envelope used between the manager and workers. Clients only need to fill
`task` when submitting work.

| Field | Type | Description |
|-------|------|-------------|
| `id` | UUID string | Event identifier |
| `state` | integer | Target state |
| `timestamp` | RFC3339 | Event creation time |
| `task` | `Task` | Task payload |

### Error response

```json
{
  "httpStatusCode": 400,
  "message": "Error unmarshalling body: ..."
}
```
