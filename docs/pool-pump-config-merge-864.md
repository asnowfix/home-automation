# pool-pump.js: one KVS value for the configuration (#864, row 4)

> Last updated: 2026-12-02. Design for a prototype. Nothing here has been measured on a device.
> Source: row 4 of `docs/pool-pump-heap-drastic-864.md` (branch `docs/864-pool-pump-heap-drastic`,
> commit `b5f6323d`). Status of each part is at the end.

## Goal

At start-up `loadConfig()` reads 22 KVS keys one by one: one `Shelly.call("KVS.Get")` per key, one
callback closure per key, a params object and a key string per call, with the `CONFIG_SCHEMA` object
(22 entries of 3 to 5 properties, 1469 B minified) alive for the whole load. Row 4 replaces this
with one KVS value read once, and removes `CONFIG_SCHEMA` from the script.

The point of this prototype is to make the effect **measurable** on `development`. The estimate below
is not a result.

## What is measured today (quoted, not re-measured)

From `docs/pool-pump-heap-drastic-864.md`, `development` (Plus1, firmware 1.7.5, not the production
Pro1), with `myhome-link.js` running:

| build | minified | `mem_peak` |
|---|---|---|
| `main` | 36714 | 21070 to 21112 |
| PR #892 (three small cuts) | 37188 | +630 B, and `myhome-link.js` hit `out_of_memory` |
| step 0 (boot forecast fetch off) | n/a | about −600 B |
| step 3a (logging off) | n/a | 0 B |

So the forecast fetch explains about 600 B of the peak and logging explains none. The rest of the
init window (config load, state load, component names) has not been separated.

## New KVS layout

One new key, `script/pool-pump/config`, holding a versioned comma-separated value:

```
1,<logging>,<eco-speed>,<day-speed>,<max-speed>,<temp-threshold>,...,<override-ms>
```

- The first element is the **pack version** (`1`). The other elements are the runtime fields, in the
  order of `pool-pump.schema.json`, as the same strings the CLI writes to the per-key values today
  (`true`/`false`, decimal numbers such as `20.0`).
- **Members:** every field that is not `cliOnly` and is not `speed`. That is 21 fields today.
- **Not members:**
  - `speed` stays its own key. `ctl pool speed` writes it at run time (`SetSpeed`), and
    `myhome/ctl/pool/setup.go` and `status.go` read it from other devices. Packing it would turn a
    one-key write into a read-modify-write of the whole value.
  - `mqtt-topic` and `night-duration` are `cliOnly`: the script never reads them.
- **Field types** in the merged set are boolean and number only. The generator refuses a string field
  in the merged set, so the separator can never appear inside a value.
- **Length:** about 21 values of 1 to 7 characters, roughly 100 to 150 characters. The Shelly KVS
  documentation (https://shelly-api-docs.shelly.cloud/gen2/ComponentsAndServices/KVS, read
  2026-12-02) says "Maximum Key Length = 42 / Maximum Value Length = 253 / Maximum Number of Keys
  Stored = 50". The older 0.14 page says 255 for the value. Neither page gives the unit or maps the
  figure to a firmware, and it is not checked against a device. The Go writer refuses a packed value
  longer than 253, the lower of the two.
- **Key count:** the new key takes one more of the device's 50 KVS entries, because the per-key
  values stay. Count them on the target device before deploying (`KVS.List`).
- **Order rule:** appending a field changes the field count, which the decoder detects (see below).
  Removing or reordering fields must bump the pack version in the schema. A generator test pins the
  field order to the version so this cannot happen by accident.

The per-key values (`script/pool-pump/<key>`) **stay**. See "What the Go CLI changes".

## What the script does at start-up

1. `KVS.Get script/pool-pump/config`.
2. If the value exists, its first element equals the pack version, and it has exactly `1 + N`
   elements: decode it into `CONFIG` (number fields with `Number()`, keep the default on `NaN`, as
   today; booleans compare to `"true"`). Then read `speed` (one more `KVS.Get`). Done: **2 KVS
   calls instead of 22.**
3. Otherwise (missing, other version, wrong count, or `KVS.Get` error): **fallback.** Read the
   per-key values one by one, as today, driven by a generated key list instead of `CONFIG_SCHEMA`.
   Then:
   - if **every** per-key read returned a value with no error, write the packed value once
     (`KVS.Set`, fire-and-forget, as `storeValue()` does). The next start takes step 2.
   - if any read failed or was missing, **do not write**. Today a failed `KVS.Get` uses the default
     for that boot only. Writing the packed value then would make a transient error permanent.

Runtime structures after the change, all generated between the existing `// >>> GENERATED` markers:

- `CONFIG`, an object literal holding the defaults (replaces the `CONFIG_SCHEMA` loop that filled it).
  Its fields are unchanged, so no other code in the script changes.
- one string with the packed field names in order, and one string with the matching per-key KVS key
  suffixes for the fallback. Types come from `typeof` of the default, so no type table is needed.

`CONFIG_SCHEMA` and the `required` check go away. No field in `pool-pump.schema.json` is
`required` today, so the check never fires (grep at `4f0d0167`).

## Migration path

There are three ways a device meets the new script:

| how | what happens |
|---|---|
| `ctl pool add` / `ctl pool setup` | the CLI writes the per-key values, then the packed value last. The script takes step 2 on its first start. |
| `ctl pool update`, or the package postinst `script update '*'` push | the device has only the per-key values. First start takes the fallback, reads them, writes the packed value. Next start takes step 2. **No value is lost**: the packed value is built from what the device already holds. |
| a per-key value is edited by hand after migration (`ctl shelly kvs set ...`) | **the script ignores it**: the packed value wins. To apply a hand edit, delete `script/pool-pump/config` and restart the script; the fallback rebuilds it from the per-key values. This is a behaviour change, documented in `docs/configuration.md`. |

The migration boot costs about what today's start costs (the same 22 reads, minus `CONFIG_SCHEMA`),
plus one `KVS.Set`. On the production Pro1 today's start is already at the ceiling (last reading
2026-11-21: `mem_peak` 23044). So the first start of the new build on the Pro1 is no safer than
today's. Running `ctl pool add` (which writes the packed value before the script starts) avoids the
fallback on the pump. See open question 2.

## What the Go CLI changes

- **Generator** (`tools/genconfigschema`): opt-in per schema with two new top-level schema fields,
  `packedKey` (`"config"`) and `packVersion` (`1`), and a per-field way to keep a field out of the
  pack (`speed`). When `packedKey` is set, the JS block becomes the `CONFIG` defaults plus the two
  name strings, and the Go output gains the ordered packed key list, the packed KVS key and the
  version. `garden.schema.json` and other schemas do not set it and generate exactly what they do
  today.
- **`internal/myhome/shelly/script/pool.go`:**
  - `setupDevice` builds the packed value from the same per-key strings it already writes, and writes
    it **after** the per-key values, so a setup that fails halfway leaves no packed value and the
    script falls back to the per-key values.
  - `RemoveDevice` deletes the packed key too. `purgeDevice` already deletes by prefix (to check).
  - `UpdateDevice`'s stale-key report knows the packed key, so it is not reported as stale.
- **Readers of per-key values are unchanged**, because the per-key values are still written:
  `myhome/daemon/pool_notices.go` (`turnover`, the speed mappings), `myhome/ctl/pool/setup.go` and
  `status.go` (`speed`, `preferred`).

## Expected heap effect, and how it was estimated

**Estimate: −1 to −3 KB of start-up peak on a start that takes step 2. About 0 on the migration
boot.** This is row 4's estimate, not a new one. It counts:

- `CONFIG_SCHEMA` (1469 B minified, an object of literals). Object data has converted to peak at
  about 1:1 or more (deleting 1.5 KB of `description:` strings gave −3584 B of peak, #439 / PR #447).
  Part of it comes back as the `CONFIG` literal and the two name strings, which are resident.
- 20 fewer `KVS.Get` round trips: per call a params object, a key string, a callback closure and a
  result object. The "~300 B per key" figure from #883 would give about −6 KB, but it is itself
  unverified (`docs/shelly-heap-allocation.md` §8.6), and PR #892 removed the per-key closures with
  no gain, which weakens it.

Against it: the fallback path, the decoder and the encoder are new resident code, kept for as long as
per-key devices may exist. PR #892 showed that adding about 474 B of resident code cost about +630 B
of peak. The net could be zero or positive. That is why it has to be measured.

The minified byte change (same minifier as the upload path) is reported with the implementation.

## How to measure it (for the device session, not done here)

On `development`, reboot between arms (`mem_peak` does not reset on script restart), N ≥ 3, same
`myhome-link.js` state in every arm:

1. `main` build (baseline).
2. new build, first start with no packed value (fallback and migration boot).
3. new build, next start (packed value present, step 2).

Arm 3 against arm 1 is row 4's effect. Arm 2 against arm 1 is the cost of the migration boot.
Capture the KVS map before arm 2 and compare the packed value to the per-key values after it.

## Open questions for the owner

1. **Do the per-key values stay for good?** This design keeps writing them, so the daemon and the CLI
   readers are unchanged and a rollback to an older script build still finds its configuration.
   Dropping them later would save KVS entries and a little CLI work, and needs the daemon readers
   moved to the packed value. Not built.
2. **Production migration timing.** Should the pump get the packed value from `ctl pool add` before
   the new script reaches it (so its first start never takes the fallback), or is the postinst push
   plus the script's own migration acceptable? This decides the release procedure, not the code.
3. **Is hand-editing a per-key value a workflow you use?** If it is, the "packed value wins" rule
   needs a CLI helper (for example `ctl pool config set`) rather than a documented delete-and-restart.
4. **KVS value limit.** The Go writer uses 253, from the docs, not from a device. The real
   value is about 150 characters, so this only matters if many fields are added.

5. **Per-key values that contain a comma** (hand-edited garbage in a numeric key) would be copied into
   the packed value as is, making its element count wrong; the next start would fall back and rewrite
   it, every start. The CLI writer refuses such values; the script does not check, to save resident
   bytes. Accepted unless you want the check.

## Device crash 2026-12-02

**Observed** (coordinator, `development`, Plus1 firmware 1.7.5, migration boot, no packed value yet): after
upload and reboot the script stopped with `Too much recursion - the stack is about to overflow`, trace
through `log()` <- `enforceOutputState()` at start-up. The packed key was not written. The heap was not
the cause.

**Cause, as established from emulator frame counts** (not reproduced on a device): the config callback
chain from the end of `loadConfig` to the first `log()` inside `enforceOutputState` has no stack headroom
left (the #474 comment at `finishContinueInit`). On main it starts from the task queue
(`processTaskQueue -> loadNextKey -> callback(true) -> ...`). In the first version of this branch
`cfgReadNext` called `cfgFinish()` synchronously, one frame deeper than main. The `KVS.Set` of the packed
value was issued in that same tick, which is why it was not written.

**Fix:** `cfgReadNext` ends with `queueTask(cfgFinish)`, so `cfgFinish` starts on a fresh task-queue stack,
exactly where main's `loadNextKey` did. No closure, no resident code added.

Frames (`new Error().stack` lines at the first `log()` inside `enforceOutputState`, including the probe
wrapper's own frame, the same for every build):

| build | migration boot | packed boot |
|---|---|---|
| origin/main 4f0d0167 | 25 | 25 |
| 3b16e9fa (crashed on device) | 26 | 26 |
| fix | 25 | 25 |

The packed boot has the same depth because `cfgGotPacked`, `cfgReadNext` (twice) and `cfgFinish` are all
entered from the task queue. Pinned by `TestPoolPumpConfig_StartupDepthNotDeeperThanMain`
(`internal/shelly/scripts/pool_pump_depth_test.go`): it fails if the depth exceeds main's 25. The
emulator has no stack limit, so this is a proxy; the fix is **verified only by frame counts, not on a
device**. The test pins a number of frames of the whole emulator stack, so a legitimate change elsewhere
on that path (a new wrapper frame) will also move it: re-measure against main before raising it.

## Status

| part | state |
|---|---|
| design (this note) | done |
| generator (`packedKey`, `packVersion`, `noPack`), pool schema opted in | done, tests in `tools/genconfigschema/packed_test.go` |
| `pool-pump.js` loader (`cfg*` functions, generated `CONFIG` block) | done, emulator tests in `internal/shelly/scripts/pool_pump_config_test.go` |
| Go CLI (`setupDevice` packed write, `RemoveDevice`, `UpdateDevice`) | done, tests in `internal/myhome/shelly/script/pool_packed_test.go`; `purgeDevice` needed no change (prefix delete) |
| docs (`configuration.md`, `pool-pump.md`) | done |
| device measurement | not done (separate session on `development`) |
| owner questions 1 to 3, 5 | open |
| migration write vs `speed` | fixed: only a failed read of a packed member blocks the write, because `speed` is not in the packed value (the spec said every per-key read, which would keep a device without a `speed` key on the fallback path forever) |

### Minified size (same path as the upload command)

`pkg/shelly/script.PrepareCode(src, true)`: tdewolff/minify, JS `Version: 2009`, then
`downgradeTemplates`. Measured with a throwaway program, not committed.

| build | minified bytes |
|---|---|
| `main` (4f0d0167) | 36714 (reproduces the recorded figure) |
| this branch | 36367 |
| delta | -347 |

Minified bytes are not heap: PR #892 showed +474 B of named functions costing +630 B of peak. The
resident code added here (`cfgSet`, `cfgDecode`, `cfgGotPacked`, `cfgGot`, `cfgReadNext`, `cfgFinish`,
`loadConfig`, the `CL` object) is paid for in source by removing `CONFIG_SCHEMA` and the per-key
closure, but whether the peak moves is exactly what the device measurement above must say.
