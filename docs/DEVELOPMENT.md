# Development Guide

## Prerequisites

- Go 1.19+ (the module targets `go 1.19`; tested with Go 1.27)
- Docker Engine (for running tasks; `task.Docker` talks to the local daemon)
- Git

## Repository layout

```
.
├── cmd/                # Cobra CLI entrypoints (manager, worker, run, status, stop, node)
├── docs/               # This documentation
├── echo/               # Separate Go module: simple HTTP echo service
├── manager/            # Manager: scheduling, health checks, stats collection
├── node/               # Node abstraction and stats retrieval
├── scheduler/          # Pluggable schedulers: roundrobin, greedy, epvm
├── stats/              # /proc-based system statistics
├── store/              # BoltDB + in-memory task/event storage
├── task/               # Task types, state machine, Docker client wrapper
├── utils/              # Retry HTTP helper and test mocks
├── worker/             # Worker: task queue, Docker execution, API
├── add_task.json       # Example task definition
├── stop_task.json      # Example stop request
├── task*.json          # Additional example task files
├── go.mod / go.sum     # Module definition
└── main.go             # Process entrypoint (registers cmd package)
```

`echo/` is a standalone module with its own `go.mod`; build it from within
`echo/`.

## Build

```sh
# Main module (manager, worker, CLI)
go build ./...

# echo module (separate)
cd echo && go build .
```

## Format and vet

```sh
gofmt -l .        # list files needing formatting
gofmt -w .        # apply formatting
go vet ./...      # static analysis
```

The project is kept `gofmt`-clean and `go vet`-clean on every commit.

## Test

```sh
go test ./...
```

Only `scheduler/` currently contains tests. New packages should add
`*_test.go` files following the existing table-driven style.

## Making changes

1. Create a feature branch: `git checkout -b feature/your-change`
2. Implement the change, keeping each commit focused on a single concern.
3. Run `go build ./...`, `go vet ./...`, `gofmt -l .`, and `go test ./...`.
4. Commit with a conventional message:
   ```
   type(scope): short description

   longer explanation if needed
   ```
   Examples:
   - `fix(worker): handle Docker client creation errors`
   - `feat(scheduler): add round-robin implementation`
   - `docs(api): document POST /tasks request body`
5. Push and open a pull request.

## Commit conventions used in this project

Recent commits follow this pattern:

```
e770f91 Fix compile errors in utils and worker packages
1a46af8 Apply gofmt formatting across the codebase
139a401 Fix node stats retrieval: close body on non-200, report real status
88f4c0e Fix scheduler scoring and candidate selection
7df9c81 Fix cmd/status: check http.Get error before reading resp.Body
bb36f30 Make State.Stringer compliant; harden cmd HTTP error handling
784196b Fix stats MemUsedPercent formula
c385a62 Propagate Docker client creation errors
89dba25 Handle HTTP server errors and add timeouts
db99ab9 Remove duplicate error check and harden type assertions
43948ad Add bounded exponential backoff to HTTPWithRetry
```

## Known limitations

- Long-running loops (`ProcessTasks`, `RunTasks`, etc.) do not yet accept a
  `context.Context` for graceful shutdown; the process is terminated by signal.
- `echo/` is a separate module and is not built by `go build ./...` in the
  root module.
- Persistent storage uses BoltDB; ensure the process has write permission to
  the database file directory.
