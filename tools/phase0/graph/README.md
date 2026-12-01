# Jig phase 0 Eino Graph probe

This directory is a standalone Go module for the phase 0.1/0.2/0.3/0.6 Eino Graph checks. It uses fixed local lambdas, not a model provider. The graph contains a real `verify -> plan` cycle and pauses before the next `plan` node at each plan-step boundary.

## Pinned environment

- Go `1.27.4`
- `github.com/cloudwego/eino` `v0.9.23`
- `modernc.org/sqlite` `v1.54.0` (pure Go SQLite driver)
- Runtime SQLite version is reported by `SELECT sqlite_version()`.

Run this on Linux or WSL. Keep the database and built binary on a native Linux filesystem; `/tmp` is used by the acceptance command. The repository may live on the shared `/d` FUSE mount.

## Build and rerun

From this directory, fetch dependencies once, then build and run with network access disabled:

```sh
go mod download
mkdir -p /tmp/jig-phase0-graph
GOTOOLCHAIN=local GOPROXY=off go build -o /tmp/jig-phase0-graph/graph-probe .
GOTOOLCHAIN=local GOPROXY=off /tmp/jig-phase0-graph/graph-probe version
GOTOOLCHAIN=local GOPROXY=off /tmp/jig-phase0-graph/graph-probe verify
```

`verify` creates scratch databases below `/tmp/jig-graph-probe-*` and removes them when it exits. Pass `--keep-dir /tmp/jig-graph-probe-evidence` to keep each run in a fresh child directory for inspection. It fails if it runs under a Go version other than `1.27.4` or outside Linux.

The verifier invokes its own executable as multiple child processes for seed, resume, fork, and topology checks. The `stage_0_2` result reports the process IDs and unique instance IDs for the seed, first step, and second step. The publication check runs in one process by design.

## Manual process-boundary run

These commands show the stage 0.2 state transitions directly. The first `step` completes plan step 1 and pauses before step 2. The second `step`, in a fresh process, completes plan step 2 and exits complete; there is no third command to finish the workflow.

```sh
/tmp/jig-phase0-graph/graph-probe seed --db /tmp/jig-phase0-graph/restart.sqlite --session restart --steps 2 --prompt 'snapshot prompt v1'
/tmp/jig-phase0-graph/graph-probe step --db /tmp/jig-phase0-graph/restart.sqlite --session restart
/tmp/jig-phase0-graph/graph-probe step --db /tmp/jig-phase0-graph/restart.sqlite --session restart
```

Use `fork --db PATH --from SESSION --session BRANCH` to copy the paused Eino checkpoint under a distinct ID. `--rename-plan NODE` is a probe-only topology mutation for confirming that a renamed graph cannot resume a checkpoint bound to the original topology.

## Preparing repeated one-step sessions

`prepare-bench` creates ready-to-run one-step sessions. IDs use the `prefix-N` form (for example `sample-1`), and each later `step` command runs one real cycle through the graph before completing.

```sh
/tmp/jig-phase0-graph/graph-probe prepare-bench --db /tmp/jig-phase0-graph/bench.sqlite --prefix sample --count 45 --steps 1
/tmp/jig-phase0-graph/graph-probe step --db /tmp/jig-phase0-graph/bench.sqlite --session sample-1
```

## Probe coverage

- **0.1:** Reproducible Linux module and scratch database, pinned Go/Eino/SQLite-driver versions, and runtime SQLite version.
- **0.2:** Separate seed, step 1, and step 2 processes; ordered plan/action/verify/completion events; step 1 runs exactly once; step 2 completes without a redundant CLI call.
- **0.3:** Two distinct forks copy the same paused historical checkpoint, then advance independently after the parent advances. A renamed plan node fails before execution with the copied checkpoint unchanged; a fork compiled with the pinned original topology resumes successfully.
- **0.6:** One process publishes workflow v1, creates its session, publishes v2, then advances both. The old session reads its original graph and prompt snapshot while the new session reads v2. An invalid config and a graph build failure each leave active v2 unchanged.

The probe does not cover concurrent writers (0.4), process-crash recovery around action/checkpoint persistence (0.5), or performance measurements (0.8). It does not attempt a real provider call for 0.7 because provider credentials were reported absent for this run; no credential values are read or printed.

## Current run record

Observed on `2026-12-02`, Linux/amd64: Go `1.27.4`, Eino `v0.9.23`, `modernc.org/sqlite v1.54.0`, SQLite runtime `3.53.3`. Both the offline build and `graph-probe verify --keep-dir /tmp/jig-graph-probe-evidence` passed.

- 0.2: separate child processes reported three distinct PIDs for seed, step 1, and step 2. Step 1 paused at completed count 1; step 2 ended at count 2. Persisted events were ordered `plan -> action -> verify -> complete` for both steps, with no first-step rerun or third CLI call.
- 0.3: each fork copied the same 1,131-byte historical checkpoint. A renamed `plan` node failed while the checkpoint remained unchanged; the original topology resumed. Two other forks each completed step 2 after the parent had advanced, without changing parent events.
- 0.6: the old session used `wf-v1` and its original prompt after publishing `wf-v2`; the new session used `wf-v2` and its replacement prompt in the same process. Both an invalid config and duplicate-node graph build failure left active `wf-v2` unchanged.

Eino's default Sonic package printed its compatibility warning to stderr and fell back to `encoding/json` under Go `1.27.4`. The JSON result remained on stdout. This probe does not evaluate model/provider behavior.
