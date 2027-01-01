# Changelog

All notable changes to HIPPO are recorded here. This project follows
[Semantic Versioning](https://semver.org/spec/v2.0.0.html), and released tags are immutable — a published release is
never rebuilt or replaced.

Entries are reconstructed from the repository's own history. For the complete commit list of any release, see its
[comparison on GitHub](https://github.com/wahidyankf/hippo/releases).

## [v0.15.0] — 2027-01-01

### Changed

- On Linux, the child CPU a shed or cancelled run records now includes the descendants it reaped, so it can be larger
  than before. Other platforms record none of the orphans they leave behind.
- HIPPO now builds with Go 1.27.5, which needs macOS 13 Ventura or later, so `darwin` releases after `v0.14.0` and
  source builds no longer run on macOS 12. Stay on `v0.14.0` on a macOS 12 host. Linux is not affected.

### Fixed

- A release commit rebuilt on another CPU now gives the same archive bytes. The compressor in Go 1.27 wrote different
  bytes on arm64 than on amd64 for some binaries, so a macOS rebuild could differ from the published Linux build. The
  release archiver now flushes the compressor every 32 KiB. The binary inside each archive is unchanged.
- On Linux, a run that is shed, stopped by a budget or limit, signalled, cancelled, or ends with a non-zero exit no
  longer leaves processes behind. Descendants that left the command group with `setsid`, a timeout wrapper, or a double
  fork are terminated with `SIGTERM` and then `SIGKILL` once their own termination grace has passed, and a member of the
  command group that appears after a stop is killed at once once the grace has passed. The launcher reaps its children
  until the kernel reports none left, so a fork chain or an orphan cannot outlive the run, and the reservation is held
  while any descendant is alive. A process that outlives `SIGKILL` or cannot be signalled is named once on standard
  error, and the run keeps waiting for it. If retirement is still running one second past the termination grace, the run
  writes one warning and keeps waiting. A signal that arrives during a second retirement pass still reaches the group. A
  zero exit leaves detached descendants running and writes one warning line with their count, and zombies are not
  counted, except a process whose main thread exited while other threads still run. A stop that a payload traps and
  answers with exit code zero still retires its descendants. A background member of the command's group can keep reading
  the terminal after the command exits, because the terminal returns to the launcher only once the group is quiet. Linux
  runs need pidfd support (Linux 5.3 or later), which the launcher checks before the command starts; without it the run
  refuses with that reason and starts nothing. The command starts with no negative `oom_score_adj`: the launcher raises
  its own negative score to `0` for the start and restores it afterwards, so the launcher keeps its protection. macOS
  and other platforms keep their previous behaviour.

## [v0.14.0] — 2026-11-29

### Added

- An optional `coordination.swapUsedWarningMiB` setting, schema 3 only and off unless a file names it. While readable
  swap in use is strictly above `swapUsedWarningMiB` MiB, the resource state is at least `warning`, with reason
  `memory-swap` unless an earlier `warning` candidate names it, so admission waits for `normal` and a running ephemeral
  child is shed after the ephemeral grace with exit `124` naming `hippo.limit.pressure-shed`. Swap in use exactly at the
  value, an unreadable swap reading, and an absent key do not fire it, and a value below `1` is refused at load with
  exit `125` naming `hippo.config.unreadable`. A file that omits the key loads and behaves exactly as before. An older
  binary refuses a file that declares it with exit `125` and `json: unknown field "swapUsedWarningMiB"`, so repin every
  consumer to `v0.14.0` or later before adding it, and delete the key to roll back. HIPPO ships no production value:
  derive it from host sampler data.

### Fixed

- The configuration reference and the tier how-to named `v0.12.0` as the release every binary needs before the
  `memoryPolicy` and `swapUsedMaxMultiple` keys are added. Those keys came with `v0.13.0`, and the text now says so.

## [v0.13.4] — 2026-11-08

### Fixed

- `hippo release assess` counts swap-outs as swap pressure only when a release window swaps out at least 1024 pages,
  which is 4 MiB at 4 KiB pages. Before this, any swap-out under the swap threshold rejected a release, so a few
  incidental swapped-out pages, such as 31 pages in a 15-minute window on a 2-vCPU, 8 GB Linux host, rejected an
  otherwise healthy release. Such a window is now accepted when its other checks pass. From 1024 swap-outs, a window
  under the swap threshold still rejects. The 2 GiB available-memory floor, memory pressure, compressor, CPU, health,
  and routed checks are unchanged, and so are exit statuses, error codes, the summary schema, and configuration.

## [v0.13.3] — 2026-11-07

### Fixed

- `hippo release assess` scales its swap-out threshold to the host's physical memory. The threshold was a fixed 4 GiB of
  available non-compressed memory, which is half the RAM of an 8 GiB host, so a single swap-out during a release
  rejected it. The threshold is now 4 GiB or 40% of `physicalMemoryBytes`, whichever is smaller, so a host with less
  than 10 GiB of physical memory gets a lower threshold; an 8 GiB host's threshold is about 3.2 GiB. A summary without
  `physicalMemoryBytes` keeps 4 GiB, and a host with 10 GiB or more behaves as before. This applies on every host that
  reports physical memory, and swap-ins still do not count. The 2 GiB available-memory floor, memory pressure,
  compressor, release CPU ceiling, routed, and health checks are unchanged, and so are exit statuses, error codes, the
  summary schema, and configuration. A release rejected only for swap-outs under the old threshold may now pass its
  other checks.

## [v0.13.2] — 2026-11-07

### Fixed

- `hippo release assess` no longer refuses every release on a host with at most two CPUs just because its CPU use is
  busy. Such a host cannot keep two whole CPUs free, so its release CPU ceiling was zero or negative, which rejected any
  release with CPU use above it, whatever its memory, health, and routed evidence showed. Its routed journeys now guard
  it instead: a schema 4 or later summary with healthy routed journeys (no failures, a measured p95 of 500 ms or less, a
  measured maximum of 2000 ms or less) is accepted when it also passes its other checks. A schema 2 or 3 summary, a
  routed journey outside its budget, failed health, and a host with more than two CPUs keep their existing rejection.
  Exit statuses, error codes, the summary schema, and configuration are unchanged; see
  [the release assessment rule](docs/reference/cli.md#hippo-release-assess).
- `hippo release assess` counts only swap-outs as swap pressure. A swap-in alone no longer rejects a release, and this
  swap-in exception applies on every host, not only small ones. A swap-out with less than 4 GiB of available
  non-compressed memory still rejects the release, and a swap-out with 4 GiB or more available is accepted when it also
  passes its other checks. The 2 GiB available-memory floor, memory pressure, compressor, health, and routed checks are
  unchanged, and so are exit statuses, error codes, the summary schema, and configuration.

## [v0.13.1] — 2026-10-30

### Fixed

- A dead reservation owner or waiter whose volume reports a new device number no longer wedges every command that reads
  the state root. When both identity links still name the recorded inode on one device, the advisory lock decides: a
  free lock retires the record with the first command, and a held lock keeps a live owner active with its ledger bytes
  unchanged. Anything less than the intact pair still fails closed with exit `125` naming `hippo.supervision.failed`,
  with a cause that names the incomplete link pair and carries no token, path, device number, or inode. The ledger
  schema, exit statuses, codes, commands, and configuration keys are unchanged, and the state root must sit on a local
  filesystem whose advisory locks every sharing process observes — see
  [Shared state root](docs/reference/state-root.md#placement).

## [v0.13.0] — 2026-10-27

### Added

- An optional `coordination.memoryPolicy` block and an optional `coordination.swapUsedMaxMultiple` setting, both schema
  3 only and both off unless a file names them. The block replaces the fixed warning and critical memory thresholds with
  shares of RAM: the warning fires while available memory is below the larger of `warningPercent` of the effective
  memory limit and `warningFloorMiB`, and the critical level follows the same shape with the critical keys. Physical
  memory stands in for an unset limit, each key is optional with the omitted key keeping its legacy fixed threshold, and
  the warning percent also governs the macOS degraded-admission window. While readable swap in use fits within
  `swapUsedMaxMultiple` of physical memory, the byte-based `swap-warning` and `swap-critical` reasons are waived;
  pressure levels (including level 4), PSI bands, compressor failure, OOM counters, and the critical paths stay fully in
  force, and a waived host still reports `swap-over-allowance` while counting is on and swap in use passes the
  allowance. A file that names neither key loads and behaves exactly as before, and no evidence schema changes. An older
  binary refuses a file that declares either key with exit `125`, so repin every consumer to `v0.13.0` or later before
  adding them, and delete the keys to roll back. HIPPO ships no production percents, floors, or multiples: the
  documented numbers are shapes only, and operators must derive working values from host sampler data in a follow-up
  before relying on them.

## [v0.12.0] — 2026-10-26

### Changed

- The `hippo tui` command and its interactive dashboard are removed, with the Bubble Tea presentation adapter, its
  terminal lifecycle, and the Charm dependencies. `status`, `watch`, `history`, and `monitor` remain the data surface,
  and the new [`hippo_watch` recipe](docs/how-to/hippo-watch.md) keeps a live view from `status --json` and
  `watch --json` in the caller's own terminal. Requesting `hippo tui` now exits `2` naming the unknown command, with
  nothing on stdout.
- The BDD suite host moves from `internal/adapters/tui` to `tests/bdd` with the neutral driver only. The
  display-annotation fixture moves with it, and the invalid-label, mixed-version, and status/watch comparison scenarios
  assert through the public commands. The v0.8.5 display leaf, the PTY integration tests, and the tmux host proofs are
  retired. Hexagonal ports and bootstrap composition are unchanged.

## [v0.11.0] — 2026-10-25

### Added

- A lifetime summary and its `history --json` row record the CPU and wall time the child's process tree used, as
  `childCpuSeconds` and `childWallSeconds`. CPU is user plus system time, and wall time runs from launch to reap. Both
  are in seconds, rounded to milliseconds. HIPPO omits both fields when it did not measure the run, as for a run that
  never started, so an absent field never means zero. A run that HIPPO shed or cancelled reports a lower bound, because
  a helper that nothing waited for is not counted. A guard nested in another guard's child counts that work in the outer
  run, so summing rows counts it twice when the inner guard also writes a row. Aggregated history rows omit both fields.
  A `v0.10.0` binary that compacts a `v0.11.0` summary drops both fields, so per-run data is complete only once every
  binary that writes to a state root runs `v0.11.0`. The summary and history schema versions are unchanged.
- An optional `very-heavy` resource tier, a last resort above `heavy`. A schema-3 file may declare it beside the three
  required tiers, with its own bounds and queue deadline; HIPPO compiles no bounds for it.
  `run --resource-tier very-heavy` exits `2` naming `hippo.args.invalid`, before identity or host sampling, unless the
  loaded file declares the tier, and the refusal names the tiers that file has. The flag and `history --resource-tier`
  accept `very-heavy` whatever the file declares. A declared tier outside the pool, a `null` or `{}` tier, or a bad
  queue deadline refuses the file with exit `125`, as the required tiers already do.
- An optional `coordination.countSwap` setting, off by default, for a schema-3 Linux host. When it is on, unused swap
  counts as memory up to an allowance: the effective memory limit rounded up to a whole GiB, or swap total when that is
  smaller. Admission, the reservation pool, shedding, and the emergency floor read the counted memory, and critical PSI
  stays critical. Swap in use above the allowance is reported as the `swap-over-allowance` advisory. It never changes
  the state or sheds work alone, and a run writes one line to standard error the first time it sees it. `status` and
  `watch` name the allowance in their text line, and their JSON and the TUI also show the headroom and the counted
  memory. `monitor` counts the swap in its transitions but prints no allowance. The status JSON gains
  `swapAllowanceBytes`, `resource.swapHeadroomBytes`, `resource.countedAvailableMemoryBytes`, and `resource.advisories`.
  macOS ignores the setting, and it must not be used on zram-backed swap. Without the setting, every output is
  unchanged.

### Fixed

- A request larger than a shared pool that live owners keep smaller no longer poisons the shared root. While the ledger
  is busy, the pool stays at the smallest size any client declared, and HIPPO queued a new client's minimum without
  checking it against that size. The next command then read a ledger it refuses, so every client on the root exited
  `125` naming `hippo.supervision.failed`. Such a request now waits without taking a queue place. Its bounded wait ends
  in the usual `124` naming `hippo.limit.capacity-deferred`, with its never-started receipt, and the ledger stays valid.
  While smaller clients keep the pool busy, such a request can wait out its whole bounded wait without being admitted. A
  root that an earlier binary already poisoned still needs the manual recovery in the
  [inspection guide](docs/how-to/inspect-evidence-and-abandoned-groups.md#when-the-root-will-not-admit-anything). No
  configuration key, exit status, or record changed, and a request that already fits the pool behaves as before.

### Compatibility

- Declaring `very-heavy` is a breaking change for every binary before v0.11.0. A v0.10.0 binary refuses such a file with
  exit `125` naming `hippo.config.unreadable` and "schema 3 contains an unknown resource tier". So does every schema-3
  release from v0.8.0. A v0.6.0 to v0.7.2 binary refuses it with exit `78` and the same message, and an earlier binary
  refuses any schema-3 file. Each refusal stops every guarded command that loads the file on that machine. Roll out in
  this order: release v0.11.0; repin every consumer on the machine and check each with `hippo version --json`; then add
  the `very-heavy` block to that machine's file. Rollback is deleting the block. Machines whose files do not declare the
  tier are unaffected. A v0.10.0 `history --resource-tier very-heavy` is refused as an unknown filter. In practice only
  the desktop needs the tier.
- Setting `coordination.countSwap` is a breaking change for every binary before v0.11.0. A v0.10.0 binary refuses a file
  that contains the key with exit `125` naming `hippo.config.unreadable` and `json: unknown field "countSwap"`, on every
  command that loads the file. Roll out in the same order as `very-heavy`: release v0.11.0; repin every consumer on the
  machine and check each with `hippo version --json`; then add `"countSwap": true` to that machine's file. Rollback is
  deleting the key. A schema-2 file that names the key is refused with exit `125` naming `hippo.config.unreadable`.

## [v0.10.0] — 2026-10-24

### Changed

- Automatic CPU capacity now uses every CPU the host reports available. HIPPO held one CPU back for itself, so a 12-core
  host offered 11 CPU, and a `balanced` profile's concurrency was one lower than the host's CPU count. Capacity is now
  the available parallelism, never below one CPU, and `maxCpu` still lowers it when set; a value at or above the host's
  CPU count leaves every CPU available. Automatic shares divide the full count, so a `minimal` owner on a 12-core host
  now reserves 12 CPU where it reserved 11, and `balanced` concurrency follows the same count. The built-in
  `constrained` and `minimal` profiles cap concurrency at 2 and 1. A Mac that wants one CPU kept for the desktop sets
  `maxCpu` to the core count minus one. No configuration key, exit status, or `hippo.*` code changed.

## [v0.9.0] — 2026-10-13

### Added

- `hippo tui` opens a keyboard-driven terminal view of running work, the registered FIFO queue, and machine capacity. It
  creates no job or reservation, and quitting it does not stop guarded work. It accepts `--interval` (default `5s`,
  minimum `1s`), `--disk-path`, `--source`, a repeatable `--tag` filter, and the shared `--config` and `--profile`
  flags. Both stdin and stdout must be terminals, and `TERM=dumb` is refused. Those refusals and an interval below `1s`
  exit `2` naming `hippo.args.invalid`. `q` exits `0`, Ctrl-C exits `130`, and SIGTERM exits `143` when no other failure
  takes precedence. The reference documentation still lists terminal lifecycle acceptance against the release build as
  pending.
- `hippo run --label <text>` sets a private display label for a live run, which only the TUI shows. Without the flag the
  label is the executable's basename. The label has no effect on admission, status totals, or receipts. An explicit
  label must be 1 to 64 ASCII characters, begin with a letter or digit, and use only letters, digits, spaces, and `.`,
  `_`, `:`, `@`, `+`, or `-`. Any other value exits `2` naming `hippo.args.invalid` before the run is queued.
- A run with a display label keeps it in a `run-display/` directory under the state root, as one small JSON record. Only
  the TUI reads it. A missing or unreadable record shows the label as unavailable and does not change accounting.

## [v0.8.5] — 2026-10-07

### Fixed

- Cancelling a queued run could leave its waiter in the shared FIFO queue, holding up the waiters behind it, when its
  cleanup started more than 100 ms after the cancellation, even with the coordination lock free. The cleanup's 100 ms
  budget was enforced by a second timer that could lapse before the cleanup tried the lock, so it refused a lock nobody
  held and left the waiter for a background retry. The cleanup now takes a free lock however late it starts. A lock that
  stays held is still refused after 100 ms, so the cancelled run still returns promptly.
- The last-resort floor now follows a profile's `extends` lineage instead of its name. Only a profile literally named
  `minimal` had it, so when no profile fitted, ordinary work whose fallback chain ended at a configured profile that
  extends `minimal`, at any depth of `extends` and with no `fallback`, set or inherited, exited `125` naming
  `hippo.policy.replan-required` ("resource profile has no usable fallback") where the built-in `minimal` would have
  run. That profile now resolves as `minimal` does, with its admission memory lowered to its critical level and its disk
  warning to the 256 MiB floor. This holds whether the profile is requested or reached through another profile's
  `fallback`. The floor applies only where a chain ends: a `minimal`-lineage profile with a `fallback`, set or
  inherited, falls back to it, and transactional and release work still replans. Where a profile's name and lineage
  disagree, lineage decides: a configured profile named `minimal` that extends `constrained` no longer takes the floor,
  and a configured `minimal` that names a `fallback` now falls back to it instead of taking the floor itself. A
  configured `minimal` without `extends` or `fallback` keeps the floor. No configuration key or JSON field changed.

### Changed

- Some diagnostics for input HIPPO already refused read differently; no exit status and no `hippo.*` code changed. A
  coordination `mode` other than `reservation` reads `unsupported coordination mode "exclusive"` where a schema 2 file
  read `unsupported schema 2 coordination mode "exclusive"`, and it is now reported before any other configuration
  error, such as a profile that extends a missing one. A schema 1 file with an unknown `mode` reports that mode where it
  read `schema 1 does not support reservation coordination`; with `"mode": "reservation"` it reads as before. A
  reservation ledger owner with a class HIPPO does not know reads
  `decode reservation ledger: unknown task class "batch"` where it read `reservation ledger owner class is invalid`, and
  a `sheddingExitCode` other than `73` or `75` is refused as the ledger is decoded, naming the value. A non-string value
  for a configuration or history field that HIPPO now decodes as a type of its own names that type where it named
  `string`: `policy.ProfileName` for `extends`, `fallback`, or `defaultProfile`, `config.coordinationMode` for `mode`,
  and `evidence.RecordedOutcome`, `evidence.RecordedBudgetOutcome`, or `policy.RecordedTaskClass` for a history row's
  `outcome`, `budgetOutcome`, or `taskClass`.

## [v0.8.4] — 2026-10-03

### Fixed

- Degraded admission on macOS now follows a profile's `extends` lineage instead of its name. Only a profile literally
  named `balanced` could admit ephemeral work under a stable macOS warning, so a configured profile that extends
  `balanced` waited out the admission window and deferred with `124` naming `hippo.limit.capacity-deferred`. Such a
  profile now admits as `balanced` does, at any depth of `extends`. Where a profile's name and lineage disagree, lineage
  decides: a configured profile named `balanced` with `extends: constrained` used the path before and no longer does. A
  configured `balanced` without `extends` still starts from the built-in `balanced` and keeps the path. No configuration
  key turns the path on or off.
- A stable macOS warning no longer sheds a running `ephemeral` child of a profile that may use degraded admission merely
  because the child was admitted under normal pressure. The grace exemption covered only a child admitted through the
  degraded path, so an identical child admitted a moment earlier was shed after the 10 s ephemeral grace with `124`
  naming `hippo.limit.pressure-shed`. Only a warning that would itself admit degraded work is excused: a warning that
  grows swap-outs or the compressor payload past their thresholds, leaves less than the warning-admission memory, or
  fails any other degraded-admission check still counts, critical pressure and a disk below its warning reserve still
  shed, and `service` children and profiles outside `balanced`'s lineage keep the class grace.

### Added

- `status --json` and `watch --json` report `profile.degradedAdmission`, `true` when the resolved profile may use
  degraded admission on macOS. Status stays schema 5; the field is additive.

### Changed

- `hippo.local.json.example` selects the built-in `balanced` profile and no longer defines a profile derived from
  `constrained`, which could never use degraded admission. The configuration reference's profile example now extends
  `balanced` and says which profiles may use the path.

## [v0.8.3] — 2026-10-02

### Fixed

- On Linux, reclaimable page cache no longer reads as used memory. HIPPO capped `availableMemoryBytes` at the cgroup's
  effective limit minus its whole `memory.current`, which counts the file cache the cgroup has read. After large
  installs on a 16 GiB hosted runner, that left about 3 GiB available while the kernel reported 14 GiB, so HIPPO fell
  under the `balanced` reserve and shed guarded work with `hippo.limit.pressure-shed`; a container whose `memory.max`
  had filled with cache read as nearly zero and deferred every run. HIPPO now subtracts the `inactive_file` that
  `memory.stat` reports, the cache the kernel reclaims first, from `memory.current` before taking the difference, as the
  kubelet does for node-pressure eviction. `MemAvailable` still caps the reading, and a cgroup with no readable
  `memory.stat` keeps the v0.8.2 reading. A consumer that drops page cache before a guarded step only to satisfy HIPPO
  can stop.

## [v0.8.2] — 2026-09-26

### Changed

- A stalled reservation activation now exits `125` and names `hippo.supervision.failed`; it returned `1` with no
  diagnostic. This is the case where HIPPO launched the child, the shared coordination lock then stayed held past the
  two-second activation window, and HIPPO stopped the child. The v0.7.2 activation-contention behaviour chose `1`. The
  exit-status contract adopted in v0.8.0 reserves `1` for a result and gives every failure HIPPO owns before or while
  starting a child the status `125`, but its remap covered only the retired pre-launch numbers and missed this
  post-launch case. A caller that branched on `1` here should branch on `125` and read the reason. The failure is still
  not retryable: the owned cleanup, the `task-failed` summary and the `started-activation-failure` receipt are
  unchanged, so the receipt still says the payload ran.
- A child shed under host pressure other than storage now names `hippo.limit.pressure-shed`, as the exit-code reference
  always said. It exited `124` naming `hippo.limit.capacity-deferred`, the reason a deferral that never started anything
  gives, because the guard handed both to the command line as one internal status. The status is still `124` and
  receipts are unchanged. A consumer that branched on `capacity-deferred` will now see a shed under its own reason: the
  payload ran, so recover it before repeating anything.
- `run --resource-tier` beside `--wait-for-admission` under schema 2 now exits `2` naming `hippo.args.invalid`, before
  enqueue or child launch; schema 3 already refused it. The wait was silently ignored: a tier sets its own queue
  deadline, so the run waited up to that deadline instead of the one asked for. A caller that passes both should drop
  `--wait-for-admission` and rely on the tier's deadline, or drop the tier to keep the explicit wait.
- Requested help now wins over a flag HIPPO cannot parse. `hippo --help --no-such-flag`,
  `hippo run --help --lease-port abc`, and the same with `-h` or with the help flag last, print that command's help to
  stdout and exit `0`. They exited `2` naming `hippo.args.invalid`, while a value checked after parsing, such as
  `--help --color bogus`, already printed help and exited `0`. A caller that relied on `2` from such a line should drop
  `--help` to get the usage check; without `--help` every one of these mistakes still exits `2`, and a `--help` after
  `--` still belongs to the guarded command.
- `hippo release` and `hippo completion` given no subcommand, or an unknown one, now exit `2` naming
  `hippo.args.invalid`, with the usage on stderr. They printed help to stdout and exited `0`, which told a script its
  work ran. `--help` still exits `0`.
- `run` refuses a flag value it cannot accept with exit `2` naming `hippo.args.invalid`, before it reads configuration
  or host evidence: an unknown `--class` or `--resource-tier`, a malformed `--tag` or `--source`, or a `--lease-port`
  outside `--lease-min`..`--lease-max` or 1–65535, or with an invalid `--lease-owner`. So does `monitor --interval` that
  is not positive. These exited `125` naming `hippo.supervision.failed` or `hippo.policy.replan-required`, and an
  unknown tier under schema 1 ran the payload. A caller that branched on `125` for them should branch on `2`.
- `--color` and `--output` accept only their documented values on every command: `always`, `never`, or `auto`, and
  `text` or `json`. Any other value now exits `2` naming `hippo.args.invalid`; it was silently ignored, so
  `--output JSON` quietly wrote no body. A caller passing another value should pass a documented one.
  `release monitor`'s own `--output` is a file path and is not checked this way.
- `run` refuses two more flag values before it reads configuration: a negative `--wait-for-admission`, and a
  `--lease-owner`, `--lease-min`, or `--lease-max` without `--lease-port`. Both exit `2` naming `hippo.args.invalid`;
  both were silently ignored and the payload ran as though they had not been given. A caller should drop them or add
  `--lease-port`.
- `run --wait-for-admission` under schema 1, with no reservation configuration, now exits `2` naming
  `hippo.args.invalid` before any payload starts. The flag bounds the schema-2 FIFO queue, which schema 1 does not have,
  so the run was admitted by the profile's own lease wait and the value asked for was silently ignored. A caller relying
  on it should drop the flag, or enable schema 2 reservation coordination to get a queue it can bound.
- `history` refuses a `--class`, `--resource-tier`, or `--outcome` value no recorded run can carry, with exit `2` naming
  `hippo.args.invalid` and the accepted values. It returned `1`, the empty result, so a misspelt filter read as "nothing
  matched". A caller that branched on `1` for such a value should correct the value; a valid filter that matches nothing
  still exits `1`.
- `status --tag` and `watch --tag` with a malformed filter now exit `2` naming `hippo.args.invalid`, before
  configuration is read, as `run` and `history` already did. They exited `125` naming `hippo.policy.replan-required`,
  which says no profile admits the request. A caller that branched on `125` here should branch on `2` and correct the
  filter.
- A `run` whose identity has no source — `--tag` given, or schema 3 in force, with no `--source` and no
  `hippo.identity.json` through `HIPPO_IDENTITY`, upward discovery, or `HIPPO_DEFAULT_IDENTITY` — now exits `2` naming
  `hippo.args.invalid`, and the diagnostic names `--source`. It exited `125` naming `hippo.policy.replan-required`,
  which says no profile admits the request, although the fix is one flag. A caller that branched on `125` here should
  branch on `2` and supply a source. An identity file that is present and invalid still exits `125`, now under its own
  reason.
- A `run` whose `hippo.identity.json` is present and invalid — unreadable, not JSON, an unknown field, or a malformed
  source or tag — now names `hippo.identity.invalid`, a new code, still exit `125`, and the diagnostic names the file.
  It named `hippo.policy.replan-required`, which says no profile admits the request and sent a reader to ask for less. A
  consumer matching that reason here should match the new code and fix or remove the file.
- `release assess` over rejected evidence names `hippo.limit.release-envelope-exceeded`, a new code, still exit `124`,
  with `retryable: false`. It named `hippo.limit.capacity-deferred` with `retryable: true`, so a retry loop re-ran an
  assessment that could only be rejected again. A consumer matching `capacity-deferred` or `retryable` here should match
  the new code and change the release instead of retrying.
- `release assess` over a summary it cannot read, or one that is not a valid summary, now exits `125` naming
  `hippo.evidence.unreadable` and prints no verdict. It printed `"accepted":false` and exited `124` as though the
  evidence had been assessed and rejected. A caller should regenerate the summary.
- `release check` reports a failed stability check on one line that names its own reason. Memory pressure or CPU use
  that does not settle still exits `124` naming `hippo.limit.capacity-deferred`. A disk below the release reserve now
  names `hippo.limit.storage-blocked`, as `run` does for the same threshold, and host evidence that cannot be collected,
  including evidence that stops arriving, exits `125` naming `hippo.host.unreadable`. Every one of these printed the
  bare reason and then a second line claiming a capacity deferral, `124`, whatever had failed. A caller retrying every
  `124` from `release check` should retry only the retryable reason.
- `status --source` and `watch --source` with a malformed value, such as `'Bad Source'`, now exit `2` naming
  `hippo.args.invalid` before configuration is read; `history --source` does the same. They exited `0` or `1` as though
  the filter matched nothing. A caller should correct the value.
- `release monitor` reports a missing or malformed `--health-url` or `--routed-origin`, a missing output, summary or
  deployment root, a negative `--duration-ms`, or an out-of-range `--service-port` as a usage mistake: exit `2` naming
  `hippo.args.invalid`. Each exited `125` naming `hippo.supervision.failed`, although nothing had been supervised.
- `history` reports an archive it cannot read as `hippo.evidence.unreadable`, a new code, still exit `125`. It named
  `hippo.evidence.unwritable`, which means the evidence root refused a write, so a reader was sent to fix permissions
  for what is a corrupt file. The archive is left untouched for inspection. A consumer matching `evidence.unwritable` on
  `history` should match the new code.
- `--help` describes `125` as HIPPO failing before, while, or after starting the work, and `2` as also covering an
  internal fault, matching the exit-code reference. A test now holds every line of the help's exit block to that
  reference.
- `watch`, `monitor`, and `release monitor` stopped by `SIGINT` or `SIGTERM` now exit `130` or `143`, the status a shell
  reports for a process a signal ended, and write no diagnostic. Stopped between samples they exited `0`, which read an
  interrupted run as a finished one; `watch` and `monitor` stopped while a sample was being collected exited `125`
  naming `hippo.supervision.failed`, which blamed HIPPO for a stop the caller asked for. `release monitor` still writes
  its summary before exiting, and one that reaches its own `--duration-ms` still exits `0`. A script that stops one of
  them with a signal and required `0` should accept `130` or `143`, or give `release monitor` a `--duration-ms` where it
  needs `0`.
- A `run` stopped by `SIGINT` or `SIGTERM` while it waited in the reservation queue or sampled the host before launch
  now exits `130` or `143` with no diagnostic, and keeps its `never-started` receipt; one waiting for a schema-1
  heavy-work lease exits the same way and writes no receipt. A run waiting in the reservation queue exited `125` naming
  `hippo.supervision.failed` with `context canceled`, which told the caller HIPPO had failed when the caller had
  cancelled work that never began. A caller that branched on `125` here should branch on `128+N` and, as before, read
  the `never-started` receipt before requeueing once. A run whose child had started still passes the child's own status
  through.
- A `run` stopped by a signal or other cancellation while it sampled the host before launch now summarizes those samples
  under a new lifetime-summary outcome, `admission-cancelled`, the reason its `never-started` receipt already gave. It
  was summarized as `capacity-deferred`, so the summary and the receipt disagreed and
  `history --outcome capacity-deferred` counted cancellations as deferrals. A queued waiter cancelled the same way still
  writes no summary, because it collects no host evidence while it waits. The JSON schema reference now lists every
  `outcome` value. A consumer that counts `capacity-deferred` summaries should count `admission-cancelled` separately;
  `history --outcome admission-cancelled` selects them.
- A `run` that HIPPO itself stops after host sampling began and before its child launches now summarizes those samples
  under a new outcome, `admission-failed`: host evidence it could no longer read, an evidence write it was refused, or a
  launch that failed. It was summarized as `capacity-deferred`, so a run that exited `125` naming
  `hippo.host.unreadable` read in `history` as a deferral that would clear on retry. A cancelled run whose
  `never-started` receipt is refused is also `admission-failed`, matching its `125` exit. A consumer that counts
  deferrals should count `admission-failed` as HIPPO failing, not the host being busy;
  `history --outcome admission-failed` selects them.
- `hippo-conformance` stopped by `SIGINT` or `SIGTERM` now exits `130` or `143`. It exited `1`, the status for consumers
  that do not conform, although a stopped run reached no verdict. It still retires every started process group,
  reconciles the checkouts, and prints what it found before exiting. A caller that treated `1` from an interrupted run
  as a conformance failure should treat `128+N` as a run to repeat, after reading stderr for a changed checkout.
- Host evidence HIPPO cannot read before launch now names `hippo.host.unreadable`, still exit `125`: a denied `/proc` or
  `sysctl` read, a failed memory or process probe, or a `--disk-path` it cannot inspect. `status` and `run` named
  `hippo.supervision.failed`, and `release check` exited `124` naming `hippo.limit.capacity-deferred`, which sent a
  caller to retry into the same unreadable host. The reference listed the code, but nothing returned it. A caller that
  retried `release check` on `124` should treat `125` as a host to repair, not a host to wait for.
- An evidence root that refuses a write before launch now names `hippo.evidence.unwritable`, still exit `125`: a state
  root HIPPO cannot create, or a sample, summary or `never-started` receipt it cannot write for lack of permission, a
  read-only file system, or no space or quota. These named `hippo.supervision.failed`, which the reference listed but
  nothing returned. A caller matching `supervision.failed` for them should match the new code; nothing was started.
  After launch both failures still name `hippo.supervision.failed`, because the work may have begun.
- A `run` whose state root refuses a coordination write before launch now names `hippo.evidence.unwritable`, still exit
  `125`: a `coordination.lock` it cannot open for update, or a reservation ledger, reservation identity, owner-metadata
  or session record it cannot write, for lack of permission, a read-only file system, or no space or quota. These named
  `hippo.supervision.failed`, although nothing had started. A caller matching `supervision.failed` for them should match
  `evidence.unwritable` and fix the permissions or free the volume of `HIPPO_ROOT`; nothing was started. A coordination
  write refused after launch still names `hippo.supervision.failed`. The reason now covers the whole state root,
  coordination files included, and the exit-code and state-root references say so.
- `hippo status` against a reservation-mode root whose `coordination.lock` it cannot open for update now exits `125`
  naming `hippo.evidence.unwritable`. It named `hippo.supervision.failed`, although `status` supervises nothing. A
  caller matching `supervision.failed` here should match `evidence.unwritable` and fix the permissions of `HIPPO_ROOT`.
- A `run --lease-port` whose port-lease root refuses the lease write before launch now exits `125` naming
  `hippo.lease.unwritable`, a new code that is not retryable. It named `hippo.supervision.failed`, although nothing had
  started. That root is `hippo-port-leases` under the temporary directory, not `HIPPO_ROOT`. A caller matching
  `supervision.failed` here should match `lease.unwritable` and fix that directory's permissions or point `TMPDIR`
  somewhere writable.
- A queued `run` stopped by a signal whose `never-started` receipt is refused now exits `125` naming
  `hippo.evidence.unwritable` instead of `130` or `143`. The receipt is what a caller reads before requeueing, so
  reporting only the signal would hide that it is missing.

### Fixed

- HIPPO read `--output` and `--color` from the guarded command's own arguments. `hippo run -- tool --output json` added
  HIPPO's failure body beneath its diagnostic, and a child's `--color always` coloured it, although the documentation
  says HIPPO interprets nothing after `--`. It now reads those flags only before `--`. A caller that wanted the body
  places `--output json` before `--`.
- `release monitor --output json` wrote a failure body, because the global flag was read from argv although the
  command's own `--output` — a raw sample path — had taken its place. It no longer does, wherever the flag is placed.
- A positional argument a command does not take, such as `hippo history extra` or `hippo status foo`, printed the root
  `Usage: hippo [flags]` block beneath a diagnostic naming the right command. It prints that command's own usage; so
  does `run` without `--`. The status is still `2` naming `hippo.args.invalid`.
- The failure body's `command` field depended on where the global flags sat: `hippo --output json history --since nope`
  named `hippo`, while the same mistake with the flag after the command named `hippo history`, and `hippo release bogus`
  named `hippo release bogus`. It now names the command that ran — `hippo history`, `hippo release` — wherever the flags
  sit. A consumer that parsed `command` needs no change unless it matched those wrong values.
- `release assess` over rejected evidence printed the rejection on a bare line and then
  `hippo: [hippo.limit.capacity-deferred] capacity deferred this work; retry when the host is quieter`, although nothing
  was deferred. The diagnostic is now one line that says what happened: `release evidence rejected: <why>`, and the
  failure body's message carries the same sentence. The status is still `124`; the reason it names is described under
  Changed.
- A `run` stopped by a signal while it was still sampling the host before admission now writes a `never-started` receipt
  with reason `admission-cancelled`, as a queued waiter already did. It wrote none, so a caller reading receipts could
  not tell that the work never started.
- A bounded wait that ran out on exhausted capacity could report the wrong reason and skip its receipt. On its last pass
  the wait asks for the shared root's coordination lock with almost no budget left, and it offered a free lock and an
  already-expired timer to the same `select`. Go chooses between ready cases at random, so HIPPO sometimes refused a
  lock nobody held: it still exited `124`, but named "another admission is updating the shared root" instead of the
  capacity deferral, and wrote no `never-started` receipt, which is what a consumer reads before requeueing. A free lock
  is now taken before any wait begins, and the timer only bounds a wait for a lock someone holds.
- A reservation that stopped at the shared root's coordination lock wrote no `never-started` receipt. When another
  admission held that lock until the wait ran out, the run exited `124` naming `hippo.limit.capacity-deferred` with no
  receipt, and a signal while it waited for the lock exited `128+N` with none. It now writes the receipt a waiter whose
  retry wait ran out or was signalled writes: `never-started` with reason `admission-deadline` or `admission-cancelled`.
  If that receipt is refused, the run exits `125` naming `hippo.evidence.unwritable`, as at the end of the retry wait. A
  caller that requeues once on a `never-started` receipt now requeues these runs too; nothing about the exit status
  changed.
- `hippo-conformance` could never skip a capacity deferral against a current binary. An allow-capacity-skip check still
  required the retired exit `75` and a progress sentence the guard does not always print. It now requires exit `124`,
  the `hippo.limit.capacity-deferred` reason, and a new `never-started` receipt, as before. A pressure shed also exits
  `124` but writes no `never-started` receipt, so it is not skipped.
- The specification stated outcomes in the retired numbers. Its scenarios and architecture now use the current contract:
  `124` for a limit, `125` for HIPPO's own failure, and the reason code. The loaded-gate test harness had the same stale
  `75` and would have refused every real capacity deferral on a saturated host.
- Documentation caught up with v0.8.0's exit vocabulary. Several transcripts still showed the retired `Error:` prefix
  and the old numbers `75`, `76` and `78`. A malformed concurrency name was documented as exit `1` rather than `2`, and
  a malformed inherited value as exit `2` rather than `125`.
- The tests of `internal/cli`, `internal/conformance`, `internal/guard` and `internal/identity` now run in the quick
  gate and CI, and every internal package runs under the race detector in the full gate. They compiled but never
  executed, so their failures could not stop a change. A scenario now fails when any package holding tests falls outside
  the gates. Running them exposed a data race: a guarded child writing to an output that is not a file, such as an
  in-memory buffer, shared that writer with HIPPO's own lines without a lock. Such outputs are now written one at a
  time. Output to a terminal, file or pipe was never affected.
- A contributor's `go test ./...` could not pass the end-to-end adapter. With no `HIPPO_BIN` set, every scenario that
  runs the binary failed on `HIPPO_BIN is required`. Under a guarded shell, whose guard exports its own binary as
  `HIPPO_BIN`, the adapter tested that unstamped build instead of the working tree, and "Version identifies the exact
  build" failed on `dev`. The adapter now keeps an inherited `HIPPO_BIN` only when it reports the test stamp
  `v0.0.0-test`, as the one `tests/e2e/run.sh` builds does; otherwise it builds the working tree with that stamp itself.
  The gates are unchanged, and nobody needs to set `HIPPO_BIN` by hand.

## [v0.8.1] — 2026-09-23

### Fixed

- `--help` named a diagnostic form HIPPO has never written. The exit block closed by telling a reader that every failure
  names its reason as `HIPPO error [hippo.area.reason]` on stderr; v0.8.0 moved diagnostics to the GNU
  `program: message` form, so HIPPO writes `hippo: [hippo.area.reason]` and always had, once that release shipped. The
  one place a reader looks to learn what to match on named a string the tool never emits. Nothing asserted that text,
  which is why the full gate passed over it in every repository that runs one; it was found by reading the published
  help against the binary's own output.

## [v0.8.0] — 2026-09-23

### Changed — breaking

- The exit vocabulary is closed and renumbered. HIPPO's own refusals returned `73`, `75`, `76` and `78`; they now return
  `124` when a limit stopped the work and `125` when HIPPO could not do its job and started nothing. A usage mistake
  returns `2` rather than `1`, and `1` now means only that the work ran and the answer is empty. The four old numbers
  sat inside the range a child may return, so the number alone never said who chose it, and no consumer branched on
  them: the `./hippo` bootstrap shared across nine repositories reached `exit 78` from one helper in sixteen call sites
  and never asked which reason produced it.
- A command that cannot be run is now reported before admission: `127` when it is not found and `126` when it exists and
  cannot be executed, matching every POSIX shell. Both were `1`.
- A failed invocation no longer writes the usage block to stdout. Everything HIPPO says about a failure goes to stderr,
  and stdout stays empty, so a consumer reading the answer never meets a flag list instead.
- Diagnostics use the GNU `program: message` form: `hippo: [hippo.area.reason] message`.
- `history` exits `1` when nothing matched, rather than `0`.

### Added

- Every failure names a reason, a namespaced `hippo.area.reason` from a closed vocabulary published in
  [Exit codes and error codes](./docs/reference/exit-codes.md). It reaches the caller on stderr and, with
  `--output json`, as `error.code` in a machine-readable body carrying `schemaVersion`, `command`, `exitCode`,
  `error.message` and `error.retryable`.
- A `--version` flag on the root command, beside the existing `version` subcommand.
- A `--color` flag honouring `NO_COLOR` and `TERM=dumb`. The default is plain text, because HIPPO's output is read by
  scripts far more often than by people.
- `--help` publishes the exit statuses HIPPO can return.
- A top-level handler turns a fault in HIPPO into a declared status and a reason, rather than a stack trace and whatever
  the runtime chose.

### Fixed

- The end-to-end behaviour adapter inherited `HIPPO_BIN` from the guard that wraps the test script, so it measured the
  checksum-pinned release already installed rather than the working tree. It now builds and runs what is being tested.

## [v0.7.2] — 2026-09-17

### Fixed

- Reservation activation now waits up to two seconds for brief shared-root contention. Concurrent repository bursts no
  longer stop an already started payload merely because peer admission transactions occupied the previous 100 ms
  lifecycle window. A genuinely stalled activation still stops owned work boundedly, returns `1`, and records
  `started-activation-failure`.

## [v0.7.1] — 2026-09-17

### Fixed

- `status` and `watch` now report every live schema-1 exclusive compatibility session as a privacy-safe legacy owner. A
  heavy owner and its session record are deduplicated, class totals are accurate, and observation never mutates
  compatibility state. Malformed state still returns `1`; a future compatibility schema still returns `76`.

## [v0.7.0] — 2026-09-17

### Added

- Exit `76` uniquely reports a live incompatible peer coordination protocol or a supported protocol document with an
  unsupported schema. `status`, `watch`, and `run` preserve that classification.

### Changed

- **BREAKING (pre-stable):** coordination mode conflicts and live schema-2 entries seen by schema 3 now return `76`, not
  `75` or `78`. Consumers must drain or upgrade and must not retry `76` as capacity.
- Capacity exit `75` is skippable only with the documented diagnostic plus a new schema-1 `never-started` receipt.
  Consumer conformance no longer uses a coordination mode conflict to synthesize capacity.
- A HIPPO-owned activation failure after payload launch returns `1`, records `task-failed`, and writes a
  `started-activation-failure` receipt instead of returning retryable `75`.
- Malformed or inaccessible coordination state returns `1` without mutation. Valid future schemas return `76` without
  mutation.
- Child-owned `75` and `76` still pass through unchanged, with `task-failed` evidence and no never-started receipt.

## [v0.6.1] — 2026-09-17

### Fixed

- History reads now accept both compact JSONL rows and the multiline JSON records produced when v0.6.0 compacted
  pretty-printed summaries. New archives always write one compact JSON object per line, so existing shared history
  remains queryable and future compaction is canonical.

## [v0.6.0] — 2026-09-17

### Added

- Schema-3 adaptive reservation policy with light, standard, and heavy launch-time resource tiers, per-tier FIFO
  deadlines, a two-owner base, and an evidence-gated third-owner burst.
- Privacy-safe repository identities and customizable run tags across live owner/waiter rows, lifetime summaries,
  history queries, and safety receipts.
- `status` schema 5 owner/waiter rows, `watch` changed-snapshot streaming, and `history` filters over current plus
  compacted summaries.
- Atomic daily gzip compaction with 7-day/512-MiB raw and 30-day/128-MiB summary windows, plus bounded never-started and
  emergency safety-stop receipts.

### Changed

- Admission now keeps one stable FIFO waiter until admission or deadline. The payload launches at most once; HIPPO no
  longer implements an outer payload retry loop.
- Tiered admission grants the largest vector that safely fits between the chosen minimum and maximum at launch time and
  never resizes a running payload.
- Transactional work remains protected during ordinary shedding but becomes the final eligible victim at the configured
  emergency memory floor. Emergency stops are explicit and never retried.
- Worktrees must live below `{repository location}/worktrees/`; the repository test gate rejects active instructions
  that prescribe sibling `*-worktrees` layouts.

## [v0.5.3] — 2026-09-09

### Fixed

- Duplicate environment keys now resolve to the **last** occurrence, matching what the guarded child observes. `os/exec`
  deduplicates its environment keeping the last entry, and HIPPO's own writer already produced that layout, but the
  reader returned the first match — so the guard could admit against one value while the process it launched read
  another. The trigger is ordinary: `append(os.Environ(), "HIPPO_SESSION="+token)` leaves a duplicate, and an ambient
  session from an outer guard shadowed the caller's explicit override, causing a spurious exit `75` instead of session
  inheritance. The same reader backs `--concurrency-env` mapping, the reservation clamp, and launcher identity
  detection.

## [v0.5.2] — 2026-09-07

### Changed

- `run --wait-for-admission` reports the deferral once instead of once per attempt. The notice reads the same every
  attempt and a long budget is hundreds of them, so repeating it buried the surrender line. The surrender still reports
  the total. Quieting is scoped to the deferral alone: storage refusals, warning-pressure admissions, and shedding
  notices stay audible on every attempt.

## [v0.5.1] — 2026-09-07

### Fixed

- The abandoned-payload report now actually fires. Because the launcher deliberately holds its identity lock for the
  whole group lifetime, the check must ask after the guard's own process rather than the lock. `status --json` reports
  `abandonedProcessGroups` for recorded groups still running after their guard has died.

## [v0.5.0] — 2026-09-07

### Added

- `run --wait-for-admission <duration>` retries a deferred owner until the budget is spent, backing off from 100 ms to a
  2 s ceiling, and still reports `75` if capacity never frees. Zero, the default, reports the deferral immediately.

### Changed

- HIPPO is hardened for the contention it exists to manage. Coordination-lock contention is treated as a normal
  condition with a defined resolution in each window: retryable `75` before admission, retryable `75` that stops an
  already-started child at activation, and a skipped observation after activation.
- Ownership cleanup that cannot take the lock leaves a reconcilable owner mark and reports a deferred-cleanup note
  rather than a failure; the next repository to take the lock completes the release.

### Fixed

- A lifetime report is no longer lost when finalization races cancellation.
- The compiled end-to-end suite budgets for a deferred admission instead of assuming an idle host.
- The child-readiness TERM trap is installed before readiness is published.
- The bootstrap reads cache timestamps through a platform branch, because GNU `stat -f` and BSD `stat -f` mean different
  things.

## [v0.4.0] — 2026-09-05

### Added

- **Schema-2 reservation coordination.** Every service, ephemeral, and transactional owner claims one fixed
  CPU-and-memory vector from a ledger shared across repositories. Admission is atomic, overflow-safe, and strict FIFO;
  host pressure thresholds remain authoritative after a vector fits.
- Automatic `balanced`, `constrained`, and `minimal` reservations use four, two, and one fair-share owners respectively.
- `run --reserve-cpu` and `run --reserve-memory-mib` request an explicit vector. An explicit reservation may be smaller
  than its automatic share but never below one CPU or 256 MiB.
- `HIPPO_RESERVED_MEMORY_BYTES` is exported to children admitted in reservation mode.
- Schema-4 status and lifetime summaries carry reservation request, allocation, wait, peak-owner, and outcome
  aggregates.

### Changed

- The effective owner limit within a shared root is the strictest limit contributed by any live owner or FIFO waiter,
  and resets only when the ledger becomes idle.
- Schema-1 configuration continues to select the v0.3.1 exclusive behavior, so the rollout is staged. HIPPO never
  creates a mixed reservation/exclusive epoch.

### Fixed

- The release asset build and its fixtures are Linux-correct.

## [v0.3.1] — 2026-09-05

### Added

- A compatibility bridge between coordination modes. Services own independent inheritable sessions while ephemeral and
  transactional work serializes on `heavy.lock`. A schema-1 `coordination-mode.json` marker advertises the active mode
  and is removed after the final session exits.

## [v0.3.0] — 2026-09-05

### Changed

- **BREAKING: renamed Resource Guard to HIPPO** — Host Infrastructure Pressure & Process Orchestrator. The repository,
  Go module, executable, release archives, environment protocol, local configuration, cache, and state namespace all use
  `hippo` or `HIPPO_*`. The former names are **not** aliases.

  Commands, flags, exit codes, JSON schemas, and supported evidence readers are unchanged. Releases published before
  v0.3.0 stay immutable, and HIPPO does not delete their local cache, configuration, or evidence.

### Fixed

- Generated reports use a standardized path.

## [v0.2.0] — 2026-09-04

### Added

- Generic Unix composition for the CLI: caller-owned standard streams, the mandatory `--` boundary for guarded commands,
  and `-` stream conventions.
- The canonical C4 architecture specification.

### Changed

- The command tree moved to Cobra.
- Linux pressure parsing was isolated from the rest of host collection.
- Shared runtime supervision was hardened.

## [v0.1.0] — 2026-09-04

### Added

- First standalone release, published as Resource Guard.

[v0.10.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.10.0
[v0.9.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.9.0
[v0.8.5]: https://github.com/wahidyankf/hippo/releases/tag/v0.8.5
[v0.8.4]: https://github.com/wahidyankf/hippo/releases/tag/v0.8.4
[v0.8.3]: https://github.com/wahidyankf/hippo/releases/tag/v0.8.3
[v0.8.2]: https://github.com/wahidyankf/hippo/releases/tag/v0.8.2
[v0.8.1]: https://github.com/wahidyankf/hippo/releases/tag/v0.8.1
[v0.8.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.8.0
[v0.7.2]: https://github.com/wahidyankf/hippo/releases/tag/v0.7.2
[v0.7.1]: https://github.com/wahidyankf/hippo/releases/tag/v0.7.1
[v0.7.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.7.0
[v0.6.1]: https://github.com/wahidyankf/hippo/releases/tag/v0.6.1
[v0.6.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.6.0
[v0.5.3]: https://github.com/wahidyankf/hippo/releases/tag/v0.5.3
[v0.5.2]: https://github.com/wahidyankf/hippo/releases/tag/v0.5.2
[v0.5.1]: https://github.com/wahidyankf/hippo/releases/tag/v0.5.1
[v0.5.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.5.0
[v0.4.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.4.0
[v0.3.1]: https://github.com/wahidyankf/hippo/releases/tag/v0.3.1
[v0.3.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.3.0
[v0.2.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.2.0
[v0.1.0]: https://github.com/wahidyankf/hippo/releases/tag/v0.1.0
