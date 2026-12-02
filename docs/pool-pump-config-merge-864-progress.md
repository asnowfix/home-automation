# Progress: pool-pump config merge prototype (#864 row 4)

Append-only log. Design: `docs/pool-pump-config-merge-864.md`.

- Baseline measured: minified size of `pool-pump.js` at origin/main 4f0d0167, through
  `pkg/shelly/script.PrepareCode(src, true)` (the upload path, tdewolff Version 2009): **36714 B**
  (source 144728 B). Reproduces the recorded figure. Throwaway program kept in the session scratchpad,
  not committed.
- Baseline of generator output: `go generate` of ctl/pool, ctl/garden and internal/myhome/shelly/script
  on 9a6f407b leaves `git status` clean (idempotent); the three gitignored Go outputs were copied aside
  to compare after the generator change.
