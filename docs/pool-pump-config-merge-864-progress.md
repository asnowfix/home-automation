# Progress: pool-pump config merge prototype (#864 row 4)

Append-only log. Design: `docs/pool-pump-config-merge-864.md`.

- Baseline measured: minified size of `pool-pump.js` at origin/main 4f0d0167, through
  `pkg/shelly/script.PrepareCode(src, true)` (the upload path, tdewolff Version 2009): **36714 B**
  (source 144728 B). Reproduces the recorded figure. Throwaway program kept in the session scratchpad,
  not committed.
- Baseline of generator output: `go generate` of ctl/pool, ctl/garden and internal/myhome/shelly/script
  on 9a6f407b leaves `git status` clean (idempotent); the three gitignored Go outputs were copied aside
  to compare after the generator change.
- Generator (tools/genconfigschema) done: schema fields `packedKey`/`packVersion`/per-field `noPack`;
  packed schemas emit a `CONFIG` block (tag renamed from CONFIG_SCHEMA only for packed schemas) with the
  defaults literal, `CONFIG_FIELDS`/`CONFIG_KEYS` (load order: packed fields first, then the noPack ones,
  so reading the unpacked tail after a decode is the same loop started at index N), `CONFIG_PACKED`,
  `CONFIG_PACK_VERSION`, `CONFIG_PACKED_KEY`. Go output gains `PoolPackedFields`, `PoolPackedKVSKey`,
  `PoolPackVersion`, `PoolPackedMaxLen`. Garden JS, garden and pool defaults Go regenerate byte-identical
  (cmp against the pre-change copies; `git status` shows garden.js untouched).
- Script: CONFIG_SCHEMA + per-key loadConfig replaced by named top-level functions (cfgSet, cfgDecode,
  cfgGotPacked, cfgGot, cfgReadNext, cfgFinish, loadConfig) over one load-state object `CL`. No schema
  field is `required` (grep), so the missingRequired logic is gone. Existing scripts package tests pass
  (34.6s) after updating the static KVS-key-length test to read CONFIG_KEYS.
- Minified size after script change: 36339 B (main: 36714 B), -375 B.
- Go side (internal/myhome/shelly/script/pool.go): `poolKVSConfig(opts)` extracted from setupDevice,
  `packPoolConfig` builds the value from the same strings (refuses a missing/empty field, a separator in a
  value, > PoolPackedMaxLen). setupDevice writes the packed key after the per-key writes, before the
  upload. RemoveDevice deletes it. UpdateDevice treats it as known. `purgeDevice` already deletes every
  key with prefix `script/pool-pump`, which covers `script/pool-pump/config`: no change needed.
  Tests: pool_packed_test.go (value, refusals, length boundary, contract with the JS block).
- Generator tests: packed_test.go (field sets, JS/Go output, validation refusals, garden regenerates
  byte-identical, pool-pump.js block up to date, field order pinned to packVersion).
- Emulator tests (pool_pump_config_test.go): a probe prepended/appended to the script source counts
  KVS.Get keys and dumps CONFIG. Cases: packed present (2 gets, CONFIG decoded, stale per-key ignored,
  packed unchanged); fallback writes the packed value equal to the per-key strings; migration then second
  boot is 2 gets; missing per-key (override-ms, speed, logging) -> default, no write; other version / too
  few / too many / empty / garbage -> fallback and rebuild; NaN element keeps its default. Mutation check:
  disabling the version check and the write guard made 2 of the tests fail.
- Docs: configuration.md (hand edits: delete the packed key and restart the script), pool-pump.md note.
- Final minified size: 36339 B vs main 36714 B (-375 B). Recorded in the note's Status section.
- Added open questions 5 (speed read failure blocks migration) and 6 (comma in a hand-edited value).
- Noticed, NOT changed (out of scope): RemoveDevice looks up PoolKVSKeys["mid_speed"], ["high_speed"],
  ["grace_delay_ms"], ["preferred_device_id"], ["pro3_device_id"], ["pro1_device_id"], ["mid_rpm"],
  ["high_rpm"], none of which are in the schema, so it calls DeleteKey with "" for them.
- Fix (requested by the spec author): `cfgGot` now clears `CL.ok` only when `i < CONFIG_PACKED`, so a
  missing/failed `speed` keeps its default and still allows the migration write. Emulator test updated
  (missing speed -> default and packed value written, equal to cfgPacked; missing override-ms/logging
  still no write). Open question 5 removed from the note. `go test ./internal/shelly/scripts/` ok (33.6s).
  Minified size now 36358 B (main 36714, delta -356).
- Device crash 2026-12-02 (stack overflow at start-up on the migration boot). Cause confirmed by emulator
  frame counts at the first log() in enforceOutputState: main 25, 3b16e9fa 26 (migration and packed boots),
  i.e. cfgReadNext calling cfgFinish synchronously added one frame. Fix: queueTask(cfgFinish) -> 25/25.
  Regression test pool_pump_depth_test.go pins 25; it fails (26) with the old line (checked). Package tests
  ok (44s). Minified 36367 B (main 36714, delta -347). Verified only by frame counts, not on a device.
