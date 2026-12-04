# Command-Line Interface

Birdman is built with [Cobra](https://github.com/spf13/cobra). The binary is
`birdman` and supports subcommands for managing the cluster.

Build it from the repository root:

```sh
go build -o birdman .
```

Then invoke it as `./birdman <command>` (or `go run . <command>` during
development).

The `manager` and `worker` commands handle SIGINT (Ctrl-C) and SIGTERM by
stopping their background loops and gracefully shutting down the HTTP server
with a 10-second timeout.

## Global usage

```
birdman <command> [flags]
```

Available commands: `manager`, `worker`, `run`, `status`, `stop`, `node`.

---

## `birdman manager`

Start the manager node (control plane).

```
birdman manager [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--host` | `-H` | `0.0.0.0` | Hostname or IP to bind |
| `--port` | `-p` | `5555` | HTTP listen port |
| `--workers` | `-w` | `localhost:5556` | Comma-separated worker addresses |
| `--scheduler` | `-s` | `epvm` | `greedy`, `roundrobin`, or `epvm` |
| `--dbType` | `-d` | `memory` | `memory` or `persistent` (BoltDB) |

**Example**
```sh
birdman manager -H 0.0.0.0 -p 5555 -w worker1:5556,worker2:5556 -s epvm -d persistent
```

The manager launches four background goroutines:
- `ProcessTasks` — dispatches pending work to workers (every 10s).
- `UpdateTasks` — polls workers for task status (every 15s).
- `DoHealthChecks` — health-checks running tasks (every 60s).
- `UpdateNodeStats` — collects node statistics (every 15s).

---

## `birdman worker`

Start a worker node (data plane).

```
birdman worker [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--host` | `-H` | `0.0.0.0` | Hostname or IP to bind |
| `--port` | `-p` | `5556` | HTTP listen port |
| `--name` | `-n` | `worker-<uuid>` | Worker name |
| `--dbtype` | `-d` | `memory` | `memory` or `persistent` |

**Example**
```sh
birdman worker -H 0.0.0.0 -p 5556 -n worker-1 -d persistent
```

The worker launches three background goroutines:
- `RunTasks` — pulls tasks from its queue and runs them via Docker (every 10s).
- `CollectStats` — gathers system stats (every 15s).
- `UpdateTasks` — checks container health and updates task state (every 15s).

---

## `birdman run`

Submit a new task to the manager.

```
birdman run [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |
| `--filename` | `-f` | `task.json` | Task definition file |

**Example**
```sh
birdman run -m localhost:5555 -f add_task.json
```

The file must contain a JSON object matching the `TaskEvent` schema (see
[API.md](API.md)).

---

## `birdman status`

List all tasks from the manager.

```
birdman status [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |

**Example**
```sh
birdman status -m localhost:5555
```

Output is a tab-separated table: ID, NAME, CREATED, STATE, CONTAINERNAME, IMAGE.

---

## `birdman stop`

Stop a running task.

```
birdman stop <taskID> [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |

`taskID` is a required positional argument.

**Example**
```sh
birdman stop 550e8400-e29b-41d4-a716-446655440000 -m localhost:5555
```

---

## `birdman node`

List cluster nodes.

```
birdman node [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |

**Example**
```sh
birdman node -m localhost:5555
```

Output is a tab-separated table: NAME, MEMORY (MiB), DISK (GiB), ROLE, TASKS.

---

## Example task file (`add_task.json`)

```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "state": 0,
  "timestamp": "2026-12-03T10:00:00Z",
  "task": {
    "id": "550e8400-e29b-41d4-a716-446655440000",
    "name": "web-server",
    "image": "nginx:latest",
    "state": 0,
    "cpu": 0.5,
    "memory": 512,
    "disk": 1024,
    "healthcheck": "/health",
    "restartpolicy": ""
  }
}
```
