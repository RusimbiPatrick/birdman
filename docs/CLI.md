# Command-Line Interface

Birdman is a Cobra CLI. Build it from the repository root:

```sh
make build          # or: go build -o birdman .
```

Commands install SIGINT/SIGTERM handlers. `manager` and `worker` cancel their
background loops and shut the HTTP server down with a 10-second timeout.

```
birdman <command> [flags]
```

## `birdman manager`

Start the control plane.

```sh
birdman manager [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--host` | `-H` | `0.0.0.0` | Listen address |
| `--port` | `-p` | `5555` | HTTP port |
| `--scheduler` | `-s` | `epvm` | `epvm`, `leastallocated`/`greedy`, or `roundrobin` |
| `--db-type` | `-d` | `memory` | `memory` or `persistent` (BoltDB) |
| `--node-timeout` | | `15s` | Mark a worker `NotReady` after this gap between heartbeats |

Workers self-register; there is no static worker list. Keep `--node-timeout`
comfortably above the worker heartbeat interval (5s).

```sh
birdman manager -H 0.0.0.0 -p 5555 -s leastallocated --node-timeout 20s
```

Background loops:

| Loop | Interval | Work |
|------|----------|------|
| `ProcessTasks` | 2s | Dispatch pending tasks |
| `Reconcile` | 3s | Scale deployments, retry failed standalone tasks |
| `UpdateTasks` | 5s | Poll ready workers for task state |
| `MonitorNodes` | 5s | Expire heartbeats, fail tasks on lost nodes |
| `DoHealthChecks` | 30s | Probe HTTP health endpoints |

Persistent mode writes `tasks.db`, `events.db`, and `deployments.db` in the
current working directory.

## `birdman worker`

Start a worker and register it with the manager.

```sh
birdman worker [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--host` | `-H` | `0.0.0.0` | Listen address |
| `--port` | `-p` | `5556` | HTTP port |
| `--name` | `-n` | `worker-<uuid>` | Worker name; must be stable across restarts |
| `--manager` | `-m` | `localhost:5555` | Manager address |
| `--advertise` | `-a` | derived | Address the manager uses to reach this worker |
| `--labels` | `-l` | none | Comma-separated `key=value` labels |
| `--db-type` | `-d` | `memory` | `memory` or `persistent` (BoltDB) |

If `--advertise` is omitted and the bind address is `0.0.0.0` or `::`, Birdman
advertises `127.0.0.1:<port>`. Set `-a` to a routable address when the manager
runs on another host.

```sh
birdman worker -n worker-a -p 5556 -l zone=a,disk=ssd
birdman worker -n worker-b -p 5557 -l zone=b,disk=hdd
```

Workers send a heartbeat every 5 seconds, inspect running containers every 10
seconds, and refresh host stats every 10 seconds. Persistent mode writes
`<name>_tasks.db` in the current working directory, which allows a restarted
worker to re-adopt its containers.

## `birdman apply`

Create or update a deployment.

```sh
birdman apply -f <deployment.json> [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--filename` | `-f` | required | Deployment manifest |
| `--manager` | `-m` | `localhost:5555` | Manager address |

```sh
birdman apply -f examples/deployment.json
# deployment/web applied (desired=2 current=2 ready=0)
```

Re-applying the same name updates desired state. Increasing `replicas` creates
new replicas; decreasing it deletes the newest eligible ones.

## `birdman get`

Read cluster state.

### `birdman get deployments`

```sh
birdman get deployments -m localhost:5555
```

```
NAME   DESIRED   CURRENT   READY   AVAILABLE   AGE
web    2         2         2       2           25 seconds
```

### `birdman get tasks`

```sh
birdman get tasks -m localhost:5555
```

```
NAME           STATE     OWNER   WORKER     CPU    MEMORY   PORTS                   AGE
web-048068ad   Running   web     worker-a   0.25   64Mi     80/tcp->0.0.0.0:32769   17 seconds
web-eb0017a2   Running   web     worker-b   0.25   64Mi     80/tcp->0.0.0.0:32768   17 seconds
```

A `*` after the state (for example `Running*`) means the task is being deleted.
`AGE` is measured from task creation.

### `birdman get nodes`

```sh
birdman get nodes -m localhost:5555
```

```
NAME       READY   CPU         MEMORY       DISK      TASKS   ADDRESS           LABELS
worker-a   True    250/4000m   64/15793Mi   1/115Gi   1       127.0.0.1:15556   disk=ssd,zone=a
worker-b   True    0/4000m     0/15793Mi    0/115Gi   0       127.0.0.1:15557   disk=hdd,zone=b
```

CPU is shown as allocated/capacity millicores; memory and disk as
allocated/capacity in MiB/GiB.

### `birdman get` flags

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |

## `birdman run`

Submit a standalone task. Failed standalone tasks are retried up to three
times.

```sh
birdman run -f <task.json> [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--filename` | `-f` | required | Task manifest |
| `--manager` | `-m` | `localhost:5555` | Manager address |

```sh
birdman run -f examples/task.json
# task/oneshot submitted (00000000-0000-0000-0000-000000000001)
```

The manifest is a `TaskEvent`; the manager consumes its `task` field. Only
`task.image` is required.

## `birdman stop`

Stop a task and remove its container. Accepts the task name shown by
`get tasks` or a UUID.

```sh
birdman stop <task-name|task-id> [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |

```sh
birdman stop oneshot
```

## `birdman delete deployment`

Delete a deployment's desired state and stop its replicas.

```sh
birdman delete deployment <name> [flags]
```

| Flag | Shorthand | Default | Description |
|------|-----------|---------|-------------|
| `--manager` | `-m` | `localhost:5555` | Manager address |

```sh
birdman delete deployment web
# deployment/web deleted
```

The command returns after the manager queues stop events. Workers stop
containers gracefully, so a large deployment may take a few seconds per
container to disappear.

## Deprecated aliases

`birdman status` and `birdman node` still work but print a deprecation notice.
Use `birdman get tasks` and `birdman get nodes`.
