# agent-droid touchpoint map

Feature -> exact files that must change. Fleet law 8 (Shayan, 2026-12-11):
every project keeps a find-anything-fast file; update it with every merged feature.
Workspace: `core/` (library + binaries) and `tests/` (black-box e2e, separate go.mod).

| Change | Files that must change |
| --- | --- |
| CLI surface (new command / flag) | `core/cli/parser.go` (argv grammar), `core/cmd/agentdroid/main.go` (dispatch), help text there; parser tests in `core/cli` |
| Runtime driver selection (sim / no-adb / adb / WineDroid) | `core/driver/driver.go` (interface + registry), `core/driver/rt.go`, per-runtime files (`sim.go`, `noadb/`), docs page `docs/site` + README runtimes section |
| no-adb runtime behavior | `core/driver/noadb/noadb.go` (session lifecycle), `state.go` (0600 state file), `lock.go` (portfile), `config.go`; hook wire protocol in `core/driver/noadb/hook.go`; tests `core/driver/noadb/*_test.go` + black-box `tests/noadb_test.go` |
| ATL (Java/automation) runtime | `core/driver/noadb/atl/` (AgentDroidDriver.java, driver_hook.c/.h, apply_hook.py, setup_atl.sh), driver wiring in `core/driver/noadb/noadb.go` ATL paths; e2e `tests/atl_*_test.go` |
| Hook handshake / identity | `core/driver/noadb/hook.go` + `core/driver/noadb/hookpeer/` peer + `core/driver/atlhook/`; any change re-runs the race-short lane |
| Wire protocol (frame format) | `core/internal/protocol/protocol.go` (+ peercred in `core/internal/runtime/peercred_*.go`), Java mirror in `core/driver/noadb/atl/AgentDroidDriver.java` |
| Socket/runtime client | `core/internal/runtime/client.go` + `backend.go`, fake for tests in `fake.go` |
| UI tree / snapshot extraction | `core/snapshot/**`, `core/internal/uitree/**` |
| Device / adb path | `core/device/adb.go` |
| App-level session orchestration | `core/app/run.go` (+ `usage.go`), `core/cmd/agentdroid/main.go` |
| APK inspector (`droid apk inspect`, PR #10 lane) | `core/apk/**` (new module on the PR branch), CLI dispatch in `core/cli/parser.go` + `core/cmd/agentdroid/main.go`, fixture-based tests |
| Black-box e2e suites | `tests/*.go` (separate go.mod; `go test -race -short ./tests` is the fleet gate), hardening contracts in `tests/hardening_test.go` |
| Docs site | `docs/site/**` (runtimes page per PR #12 lane) |
| CI gates | `.github/workflows` lanes: core, test, tests, verify, smoke, fuzz, longfuzz, race-short - workflow edits stay gated on Shayan's authorization |
