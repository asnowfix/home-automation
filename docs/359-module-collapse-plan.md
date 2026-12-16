# #359 — collapse the Go modules: root + root-independent libraries

Status: in progress. Replaces PR #395, which merged into the long-lived integration branch
`worktree-feature+golang-expert-review` and never reached `main` (see #564, umbrella #368).

## Target

`go.work` lists exactly **8** modules, down from 69:

| module | why it is a module |
|---|---|
| `.` (root) | the app: `myhome/`, `internal/`, `hlog`, `pkg/version`, tools |
| `pkg/shelly` | Shelly Gen2+ RPC client (one module; was 16 sub-modules) |
| `pkg/devices` | device interfaces; imports nothing of the repo; `pkg/shelly` depends on it |
| `pkg/sfr` | SFR box local API client |
| `pkg/beem` | Beem Energy API client |
| `pkg/roomba` | iRobot / Roomba client |
| `pkg/tapo` | Tapo client |
| `pkg/ubus` | OpenWrt ubus client |

Rule: a library module must never import the root module. `make check-boundaries` enforces it in CI.
`pkg/version` is ldflags glue imported only by root code, so it folds into root.

## Why a fresh collapse, not a merge of the integration branch

A trial merge of the branch into `main` (2026-12-16) conflicts in 146 files, ~35 of them real code,
613 commits apart. The collapse itself is mechanical (every module path equals its directory path, so no
import rewrites). Only the couplings below need code changes, and the branch's wider `pkg/shelly` API
cleanup (#360) is deliberately left out: it is not module work.

## Couplings to cut

| library | imports | fix |
|---|---|---|
| `pkg/shelly` | `internal/myhome/net` (blank) | dead import (no `init()` in that package): delete |
| `pkg/shelly` | `internal/shelly/scripts` (`GetFS()`) | `shelly.Init` takes the scripts `fs.FS`; callers pass it |
| `pkg/shelly/script` | `hlog` | injected `logr.Logger` |
| `pkg/shelly/script` test | `internal/shelly/scripts` | move the test next to `internal/shelly/scripts` |
| `pkg/beem` | `hlog`, `myhome/mqtt` | injected `logr.Logger`; local `Publisher` interface (branch commit `94ef2549`) |

## Steps (each leaves the tree building)

- [ ] 1. Cut the couplings above, in the current multi-module layout.
- [ ] 2. Fold the 16 `pkg/shelly/*` sub-modules into `pkg/shelly`.
- [ ] 3. Fold every other non-library module into root.
- [ ] 4. `replace` directives for the 7 libraries in the modules that need them (so `go mod tidy` and
      `GOWORK=off` builds resolve siblings).
- [ ] 5. `make check-boundaries`; Makefile / `.goreleaser.yml` / workflows / `dependabot.yml` / CLAUDE.md:
      drop the sub-module loops and the "go generate sub-module gap" checklist.
- [ ] 6. `make build`, Go tests in every module, `make check-boundaries`, CI.

## Out of scope (stay on the integration branch)

Everything else on `worktree-feature+golang-expert-review`: the RPC registry rewrite (#361), the `pkg/shelly`
public API cleanup (#360), DI (#362) and the rest of #368.
