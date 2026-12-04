# REST API Reference

Birdman exposes two HTTP APIs: one on the **manager** and one on each
**worker**. Both are built with [go-chi/chi](https://github.com/go-chi/chi).

## Manager API

The manager listens on the host/port given by `-H` and `-p` (default
`0.0.0.0:5555`).

### `POST /tasks`
Create and schedule a new task.

**Request body** — a `TaskEvent` JSON object:
```json
{
  "ID": "550e8400-e29b-41d4-a716-446655440000",
  "State": 0,
  "Timestamp": "2026-12-03T10:00:00Z",
  "Task": {
    "ID": "550e8400-e29b-41d4-a716-446655440000",
    "Name": "web-server",
    "Image": "nginx:latest",
    "State": 0,
    "Cpu": 0.5,
    "Memory": 512,
    "Disk": 1024,
    "HealthCheck": "/health",
    "RestartPolicy": ""
  }
}
```

> **Field names:** Go's `encoding/json` emits the struct field names (`ID`, `Name`,
> `State`, …). Decoding is case-insensitive, so lowercase names are also accepted.
> The example files in the repository (`add_task.json`, `task*.json`) use the
> capitalized form.

**Responses**
- `201 Created` — task accepted and scheduled. Body: the created `Task`.
- `400 Bad Request` — invalid JSON body.
- `500 Internal Server Error` — scheduling or worker communication failure.

### `GET /tasks`
List all known tasks.

**Response**
- `200 OK` — JSON array of `Task` objects.

### `DELETE /tasks/{taskID}`
Schedule a running task to be stopped.

**Response**
- `204 No Content` — stop requested.
- `400 Bad Request` — missing or invalid `taskID`.
- `404 Not Found` — task does not exist.

### `GET /nodes`
List registered worker nodes.

**Response**
- `200 OK` — JSON array of `Node` objects.

---

## Worker API

Each worker listens on the host/port given by `-H` and `-p` (default
`0.0.0.0:5556`).

### `POST /tasks`
Enqueue a task for execution.

**Request body** — a `TaskEvent` JSON object (same shape as manager).

**Response**
- `201 Created` — task accepted. Body: the `Task`.
- `400 Bad Request` — invalid JSON body.

### `GET /tasks`
List tasks currently known to this worker.

**Response**
- `200 OK` — JSON array of `Task` objects.

### `GET /stats`
Return the worker's system statistics.

**Response**
- `200 OK` — a `Stats` object:
```json
{
  "MemStats": {
    "mem_total": 16777216,
    "mem_available": 8388608
  },
  "DiskStats": {
    "all": 524288000,
    "used": 262144000,
    "free": 262144000
  },
  "CpuStats": {
    "id": "",
    "user": 1000,
    "nice": 0,
    "system": 500,
    "idle": 8000,
    "iowait": 100,
    "irq": 0,
    "softirq": 50,
    "steal": 0,
    "guest": 0,
    "guest_nice": 0
  },
  "LoadStats": {
    "last1min": 0.5,
    "last5min": 0.4,
    "last15min": 0.3,
    "process_running": 2,
    "process_total": 150,
    "last_pid": 12345
  },
  "TaskCount": 3
}
```

The nested `MemStats`, `DiskStats`, `CpuStats` and `LoadStats` values come from
[goprocinfo](https://github.com/c9s/goprocinfo) and use snake_case JSON tags.

### `GET /tasks/{taskID}`
Inspect a running container for a task.

**Response**
- `200 OK` — container inspect details.
- `400 Bad Request` — missing or invalid `taskID`.
- `404 Not Found` — task not found on this worker.
- `500 Internal Server Error` — Docker inspect failure.

### `DELETE /tasks/{taskID}`
Stop and remove a task's container.

**Response**
- `204 No Content` — stop requested.
- `400 Bad Request` — missing `taskID`.
- `404 Not Found` — task not found.

---

## Shared types

### `Task`
| Field | Type | Description |
|-------|------|-------------|
| `id` | string (UUID) | Task identifier |
| `name` | string | Human-readable name |
| `image` | string | Docker image to run |
| `state` | int | `0`=Pending, `1`=Scheduled, `2`=Running, `3`=Completed, `4`=Failed |
| `cpu` | float64 | CPU cores requested |
| `memory` | int64 | Memory limit (MiB) |
| `disk` | int64 | Disk limit (GiB) |
| `healthcheck` | string | HTTP path for health checks |
| `restartpolicy` | string | Docker restart policy |
| `containerid` | string | Docker container ID once running |
| `starttime` | string (RFC3339) | When the task started |
| `finishtime` | string (RFC3339) | When the task finished |
| `hostports` | map[string]string | Exposed host port bindings |
| `restartcount` | int | Number of restarts attempted |

### `Node`
| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Node name |
| `ip` | string | Node IP |
| `api` | string | Worker API URL |
| `memory` | int64 | Total memory (bytes) |
| `disk` | int64 | Total disk (bytes) |
| `role` | string | Node role (`worker`) |
| `taskcount` | int | Number of tasks assigned |

### Error response
```json
{
  "httpstatuscode": 400,
  "message": "Error unmarshalling body: ..."
}
```
