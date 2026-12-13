# Development Guide

## Prerequisites

- Go 1.19+ (the module targets `go 1.19`; tested with newer toolchains)
- Docker Engine with a reachable socket
- Git

The user running Birdman needs permission to talk to the Docker daemon. On Linux
this usually means membership in the `docker` group or a suitable socket mode.

## Repository layout

```
.
├── cmd/            # Cobra commands
├── deployment/     # Deployment type, validation, status view
├── docs/           # Architecture, API, CLI, development docs
├── examples/       # Task and deployment manifests
├── manager/        # Control plane, scheduling, reconciliation, health checks
├── node/           # Node capacity, allocations, labels, readiness
├── scheduler/      # Pluggable placement policies
├── stats/          # /proc-based host metrics
├── store/          # In-memory and BoltDB stores
├── task/           # Task model, state machine, Docker wrapper
├── worker/         # Worker loops, task execution, worker API
└── main.go
```

`echo/` is a separate Go module containing a tiny HTTP echo service used by the
original course exercises. It is not part of the root module build.

## Build, format, test

```sh
make build      # go build -o birdman .
make fmt        # gofmt -w .
make vet        # go vet ./...
make test       # go test ./...
make lint       # vet + test
```

The project is kept `gofmt`-clean and `go vet`-clean.

Unit tests cover:

- scheduler filters (readiness, selectors, CPU/memory/disk) and all three
  scoring policies;
- node capacity accounting, label matching, heartbeats, and cloning;
- manager dispatch, reservations, retries, deployment scale-up/scale-down, and
  failed-replica replacement;
- node registration, heartbeat timeout, and task failure on node loss;
- health-check thresholds and published-port URL construction;
- task state transitions;
- worker loop shutdown and port-binding selection.

## Manual end-to-end checklist

This is the scenario used to validate real Docker execution. It assumes a
single host and ports `15555`–`15557`.

```sh
make build
mkdir -p /tmp/birdman-e2e
BIN=$PWD/birdman
MANAGER=127.0.0.1:15555

# 1. Control plane and two self-registering workers
$BIN manager -H 127.0.0.1 -p 15555 -s leastallocated --node-timeout 10s \
  >/tmp/birdman-e2e/manager.log 2>&1 &
$BIN worker -H 127.0.0.1 -p 15556 -n worker-a -m $MANAGER -l zone=a,disk=ssd \
  >/tmp/birdman-e2e/worker-a.log 2>&1 &
$BIN worker -H 127.0.0.1 -p 15557 -n worker-b -m $MANAGER -l zone=b,disk=hdd \
  >/tmp/birdman-e2e/worker-b.log 2>&1 &

sleep 3
$BIN get nodes -m $MANAGER

# 2. Declarative deployment reaches two running replicas
$BIN apply -m $MANAGER -f examples/deployment.json
sleep 10
$BIN get deployments -m $MANAGER
$BIN get tasks -m $MANAGER

# 3. Published ports serve HTTP (read them from get tasks)
curl http://localhost:<published-port>/

# 4. Scale down and up by editing replicas, then re-applying
$BIN apply -m $MANAGER -f examples/deployment.json
$BIN get deployments -m $MANAGER

# 5. Node loss: kill worker-b and remove its container (a dead node takes its
#    containers with it), then watch the replica get replaced
kill -9 <worker-b-pid>
docker rm -f web-<replica-on-worker-b>
sleep 25
$BIN get nodes -m $MANAGER
$BIN get deployments -m $MANAGER

# 6. Restart worker-b and verify it becomes Ready again
$BIN worker -H 127.0.0.1 -p 15557 -n worker-b -m $MANAGER -l zone=b,disk=hdd \
  >/tmp/birdman-e2e/worker-b-restart.log 2>&1 &

# 7. Delete the deployment; all replicas reach Completed and containers disappear
$BIN delete deployment web -m $MANAGER
sleep 40
$BIN get tasks -m $MANAGER
docker ps --format '{{.Names}}'

# 8. Node selector
$BIN apply -m $MANAGER -f examples/deployment-zone-b.json
$BIN get tasks -m $MANAGER   # every replica should be on worker-b
```

### Persistent-manager restart

Run the manager and workers from a dedicated directory so the BoltDB files are
easy to find:

```sh
mkdir -p /tmp/birdman-persist && cd /tmp/birdman-persist
$BIN manager -d persistent >manager.log 2>&1 &
$BIN worker -n worker-a -p 5556 -d persistent >worker-a.log 2>&1 &
$BIN apply -f /path/to/birdman/examples/deployment.json
sleep 10

# Restart only the manager; workers keep heartbeating.
kill <manager-pid>
$BIN manager -d persistent >manager-restart.log 2>&1 &
sleep 10
$BIN get deployments
$BIN get tasks            # replicas remain assigned to worker-a
```

Check that the deployment is still present, no duplicate replicas were created,
and the node re-registers with its allocations restored.

## Code conventions

- Keep scheduling logic pure: `scheduler` must not mutate nodes or talk to the
  manager.
- Hold `Manager.mu` only for shared state, never across worker HTTP calls.
- Persist a task before enqueueing its event.
- Release a reservation exactly once, on the terminal transition.
- Prefer table-driven tests and `httptest` servers to Docker for unit tests.
- Use conventional commits, for example:
  - `feat(scheduler): add least-allocated placement`
  - `fix(manager): recover from a stop request for a missing task`
  - `docs(api): document deployment endpoints`

## Commit checks

Before each commit:

```sh
gofmt -l .        # should print nothing
go vet ./...
go test ./...
go build ./...
```

Keep commits focused: model changes, scheduling, reconciliation, CLI, and docs
should not be mixed unless they are inseparable.

## Known development notes

- Docker's Go SDK version and client API negotiation can differ from the daemon;
  the project currently works with the pinned `v20.10.6+incompatible` module
  against newer daemons using API negotiation.
- Image pulls happen synchronously on first use, so the first replica can take
  longer to become `Running`.
- Container stops use Docker's default 10-second grace period. Tests that stop
  several containers must allow roughly 10 seconds per container.
- Heartbeats are fixed at 5 seconds. Keep the manager's `--node-timeout`
  comfortably above that to avoid readiness flapping.
