# agent-droid touchpoint map

Standing-law 8 file (feature -> exact files that must change). Read before
touching anything; update with every merged feature. Go workspace: `go.work`
spans `core/` and `tests/` as separate modules.

| Feature area | Files that must change |
| --- | --- |
| Driver protocol contract | `core/docs/DRIVER_PROTOCOL.md` + `core/driver/driver.go` (interface) + `core/driver/rt.go` (runtime switch) |
| New runtime driver | `core/driver/` (new subdir) + `core/driver/rt.go` (registration) + `tests/` e2e suite (new file) + `docs/site/` fragment when user-facing |
| no-adb runtime (launch/close/keepalive) | `core/driver/noadb/noadb.go` + `core/driver/noadb/state.go` (per-launch state file) + `core/driver/noadb/lock.go` (per-launch socket dir) + `core/driver/noadb/config.go` + `tests/noadb_test.go` |
| Hook trust boundary / handshake | `core/driver/noadb/hook.go` (client side) + `core/driver/noadb/atl/atlhook/` (Java + native hook) + `tests/noadb_test.go` (fixture classification) |
| ATL lifecycle / crash recovery | `core/driver/noadb/atl/` + `core/app/run.go` (close/launch paths) + `tests/atl_test.go` + `tests/atl_lifecycle_test.go` |
| sim runtime | `core/driver/sim.go` + `core/driver/sim_state_test.go` + `tests/sim_test.go` |
| CLI commands / parser | `core/cli/parser.go` + `core/cmd/agentdroid/main.go` (wiring) + `tests/parser_test.go` + `tests/parser_fuzz_test.go` + `tests/session_parser_test.go` |
| APK inspect (rides PR #10 until merged) | `core/apk/` (new pkg) + `core/cmd/agentdroid/main.go` (`droid apk inspect`) + fixture provenance doc in `core/apk/testdata/` |
| Runtime server / protocol wire | `core/internal/protocol/` + `core/internal/runtime/` (client, backend, process) + `tests/integration_test.go` + `tests/hardening_test.go` |
| Structured UI tree | `core/internal/uitree/` (parse + fuzz) |
| Snapshots / refs | `core/snapshot/` + `tests/snapshot_test.go` + `tests/snapshot_fuzz_test.go` |
| Device / adb layer | `core/device/adb.go` + `tests/device_test.go` |
| Memory / session accounting | `core/app/usage.go` + `tests/memory_test.go` + `tests/session_gates_test.go` |
| Docs site fragments | `docs/site/index.html` + `docs/site/frag-*.html` (runtimes fragment rides PR #12) |
| WineDroid driver (rides PR #8 until merged) | `core/driver/winedroid/` + `core/driver/rt.go` + `docs/site/` runtimes fragment |

Never modify: `.github/workflows`, CODEOWNERS, `.env`, Dockerfiles,
dependency declarations or lockfiles (builder law). Zero new dependencies is
the standing constraint for this repo.
