# Birdman

Birdman is a distributed **task orchestrator** designed to schedule, execute,
and monitor Docker-based tasks across multiple worker nodes. It provides a
manager/worker control plane, pluggable scheduling algorithms, REST APIs, and
persistent task storage.

Inspired by *Build an Orchestrator from Scratch* by Tim Boring.

## Features

- **Task scheduling** — round-robin, greedy, and Enhanced PVM (E-PVM)
  algorithms; pluggable `Scheduler` interface.
- **Task execution** — Docker container lifecycle (start/stop/inspect) on
  worker nodes.
- **Task monitoring** — periodic health checks and automatic restart of failed
  tasks (up to 3 attempts).
- **Statistics collection** — `/proc`-based memory, disk, CPU, and load stats.
- **REST APIs** — manager and worker HTTP APIs for task and node management.
- **Pluggable storage** — in-memory or BoltDB-backed task/event store.
- **Cobra CLI** — `manager`, `worker`, `run`, `status`, `stop`, `node`.

## Documentation

| Document | Contents |
|----------|----------|
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Components, data flow, concurrency model |
| [docs/API.md](docs/API.md) | Manager and worker REST API reference |
| [docs/CLI.md](docs/CLI.md) | Cobra command-line reference |
| [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) | Build, test, lint, and contribution guide |

## Project structure

```
.
├── cmd/                # Cobra CLI commands
├── docs/               # Project documentation
├── echo/               # Separate Go module: HTTP echo service
├── manager/            # Manager (control plane)
├── node/               # Node abstraction and stats
├── scheduler/          # Scheduling algorithms
├── stats/              # System statistics collection
├── store/              # Task/event storage (BoltDB / in-memory)
├── task/               # Task types, state machine, Docker wrapper
├── utils/              # Retry helper and test mocks
├── worker/             # Worker (data plane)
├── add_task.json       # Example task definition
├── stop_task.json      # Example stop request
├── task*.json          # Additional example task files
├── go.mod / go.sum     # Go module definition
└── main.go             # Process entrypoint
```

## Installation

```sh
git clone https://github.com/RusimbiPatrick/birdman.git
cd birdman
go mod tidy
go build ./...
```

The `echo/` service is a separate module — build it from within `echo/`.

## Quick start

### 1. Start the manager

```sh
go run ./cmd/manager.go  # or: birdman manager
# Defaults: -H 0.0.0.0 -p 5555 -w localhost:5556 -s epvm -d memory
```

### 2. Start a worker

```sh
go run ./cmd/worker.go  # or: birdman worker
# Defaults: -H 0.0.0.0 -p 5556 -n worker-<uuid> -d memory
```

### 3. Submit a task

```sh
go run ./cmd/run.go -f add_task.json
# or: birdman run -m localhost:5555 -f add_task.json
```

### 4. Check status

```sh
go run ./cmd/status.go
# or: birdman status -m localhost:5555
```

## Configuration

| Component | Flag | Default | Options |
|-----------|------|---------|---------|
| Manager scheduler | `-s` | `epvm` | `greedy`, `roundrobin`, `epvm` |
| Manager DB | `-d` | `memory` | `memory`, `persistent` |
| Worker DB | `-d` | `memory` | `memory`, `persistent` |

## API

See [docs/API.md](docs/API.md) for the full manager and worker REST API
reference.

## CLI

See [docs/CLI.md](docs/CLI.md) for the command-line reference.

## Contributing

See [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) for build, test, and commit
guidelines.

## License

MIT License.

## Acknowledgments

- [Go](https://golang.org/)
- [Cobra](https://github.com/spf13/cobra) — CLI framework
- [Chi](https://github.com/go-chi/chi) — HTTP router
- [BoltDB](https://github.com/boltdb/bolt) — embedded key/value store
- [goprocinfo](https://github.com/c9s/goprocinfo) — `/proc` statistics
- **Tim Boring** — *Build an Orchestrator from Scratch*, which inspired this project
