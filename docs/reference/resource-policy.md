# Resource policy

The thresholds and profiles HIPPO uses to classify host evidence and decide admission. These are compiled defaults.
Local configuration can never cross the immutable floors — one CPU, 256 MiB, and at most 20 owners — and a profile's
`memoryReserveMinMiB` never goes below 128 MiB, nor its `noSwapMemoryReserveMinMiB` below 256 MiB. Within those limits a
profile override may move a compiled profile value either way, and under schema 3 the configuration file defines the
resource tiers.

## Profiles

Ordinary work resolves `balanced` → `constrained` → `minimal` from effective memory, available memory, disk, CPU, and
swap capability. The first profile that fits is used.

| Profile       | Automatic reservation owners |
| ------------- | ---------------------------- |
| `balanced`    | 4                            |
| `constrained` | 2                            |
| `minimal`     | 1                            |

A resolved profile appears in `HIPPO_PROFILE`, in `status` output, and in every lifetime summary alongside the
`fallbackChain` that produced it.

## Task classes

| Class           | Strict? | Shed under pressure?                                              |
| --------------- | ------- | ----------------------------------------------------------------- |
| `ephemeral`     | No      | Yes — selected first, newest owner first; 10 s warning grace      |
| `service`       | No      | Yes — only when no eligible ephemeral remains; 30 s warning grace |
| `transactional` | Yes     | Only as the last resort at the schema-3 emergency floor           |
| `release`       | Yes     | Not applicable — release commands only                            |

`transactional` and `release` are strict: they do not fall back to a safer profile. A misfit replans with exit `125`
naming `hippo.policy.replan-required` instead.

## Thresholds

Every command — `run`, `status`, `watch`, `monitor`, and `release check` — assesses host evidence against the resolved
profile's thresholds, which `profilePolicy` in `internal/policy/profiles.go` derives from the host itself. None is a
fixed byte count. Two capacities feed them:

- **Effective memory** — the cgroup or container limit where one applies, otherwise physical memory.
- **Disk capacity** — the total size of the filesystem holding `--disk-path`, or its free space when the total is
  unknown.

### Profile reserves

Each reserve is a percentage of its capacity, rounded up and then clamped between a minimum and a maximum
(`BuiltinCatalog` in `internal/policy/profiles.go`). The no-swap memory reserve replaces the memory reserve when the
sample's `swapState` is `unavailable`.

| Profile       | Memory reserve       | No-swap memory reserve | Disk reserve        | Concurrency cap | CPU ceiling |
| ------------- | -------------------- | ---------------------- | ------------------- | --------------- | ----------- |
| `balanced`    | 15%, 1–4 GiB         | 20%, 1–4 GiB           | 10%, 2–20 GiB       | none            | 85%         |
| `constrained` | 10%, 512 MiB – 2 GiB | 15%, 512 MiB – 2 GiB   | 5%, 1–8 GiB         | 2               | 92%         |
| `minimal`     | 5%, 128–512 MiB      | 10%, 256–768 MiB       | 2%, 256 MiB – 1 GiB | 1               | 98%         |

Concurrency is the available parallelism, at least one, and never above the profile's cap.

### Derived thresholds

| Threshold                       | Value                                                                       |
| ------------------------------- | --------------------------------------------------------------------------- |
| Admission memory                | the memory reserve; less available memory is `memory-warning`               |
| Critical memory                 | half the memory reserve, at least 64 MiB; less is `memory-critical`         |
| Warning-window admission memory | 25% of effective memory, clamped to 4–8 GiB (macOS degraded admission)      |
| Disk warning                    | the disk reserve; less free space is `disk-warning`                         |
| Disk critical                   | the immutable 256 MiB floor; less free space is `disk-critical`             |
| Swap-out warning                | 0.4% of effective memory, clamped to 64–128 MiB, swapped out per window     |
| Swap-out critical               | 1.6% of effective memory, clamped to 256–512 MiB, swapped out per window    |
| Compressor warning              | payload at 37.5% of effective memory and growth of 3.125% per window        |
| Compressor critical             | payload at 50% of effective memory and growth of 6.25% per window           |
| CPU admission                   | utilization at or below the profile's CPU ceiling for 3 consecutive samples |

A swap or compressor threshold compares growth measured over the trend window. Swap pressure is not assessed when
`swapState` is `unavailable`.

Worked example: a 16 GiB host with swap, on `balanced`, reserves 15% of 16 GiB, 2.4 GiB. Below 2.4 GiB available it
reads `memory-warning`; below 1.2 GiB, `memory-critical`. A 32 GiB host reaches the 4 GiB maximum reserve, so its
warning starts at 4 GiB and its critical level at 2 GiB.

A schema-3 `coordination.memoryPolicy` block replaces the admission, critical, and warning-window rows above with shares
of RAM; see [RAM-proportional thresholds](#ram-proportional-thresholds). Without the block, every row reads as printed
here.

When no profile fits, ordinary work still resolves to the profile that ends its fallback chain, the one with no
`fallback`, when that profile's lineage reaches `minimal`: built-in `minimal`, or a configured profile whose `extends`
lineage reaches `minimal`. That profile's admission memory is lowered to its critical level and its disk warning to the
256 MiB floor. A `minimal`-lineage profile with a `fallback`, set or inherited, falls back to it instead. A chain that
ends at any other profile, such as a `constrained`-lineage profile with no `fallback`, has no usable fallback and fails
with `125` naming `hippo.policy.replan-required`. Strict classes replan instead.

### Fixed signals

Some evidence carries its own fixed level, independent of profile (`MemoryState` and `ResourceAssessment` in
`internal/policy/policy.go`):

- **macOS memory pressure** — level 2 is warning; level 4, or an unavailable compressor, is critical.
- **Linux PSI** — `some avg10` of 10 or more is warning; `some avg10` of 25 or more, or `full avg10` of 5 or more, is
  critical, reported as `memory-psi`. While swap counting is on, the warning band does not count within the swap
  allowance (see [Swap allowance](#swap-allowance)).
- **OOM counters** — any increase in `oomEvents` or `oomKillEvents` between samples is critical, reported as
  `memory-oom`.

### Timing

| Setting                 | Value                                                                      |
| ----------------------- | -------------------------------------------------------------------------- |
| Sample interval         | 1 s                                                                        |
| Trend window            | 15 s                                                                       |
| Admission window        | 16 s                                                                       |
| Ephemeral warning grace | 10 s                                                                       |
| Service warning grace   | 30 s                                                                       |
| Termination grace       | 10 s                                                                       |
| Bounded FIFO lease wait | 5 min; a schema-3 tier's queue deadline; a schema-2 `--wait-for-admission` |

The 5-minute lease wait is why a deferred owner can sit at the FIFO head for a long time before returning `124`. It is
not a hang.

## Schema-3 resource tiers

| Tier       | Launch-time CPU | Launch-time memory | FIFO deadline |
| ---------- | --------------- | ------------------ | ------------- |
| `light`    | 1–2             | 1–2 GiB            | 30 minutes    |
| `standard` | 2–4             | 3–6 GiB            | 90 minutes    |
| `heavy`    | 4–8             | 8–16 GiB           | 4 hours       |

These are the compiled tiers, and the values the recommended schema-3 configuration sets. Under schema 3, each tier's
bounds and `queueDeadline` come from the configuration file, which may set any positive deadline and any bounds that fit
the pool — see [configuration](./configuration.md#adaptive-schema-3).

A fourth tier, `very-heavy`, is optional and has no compiled bounds. A schema-3 file that declares it sets its bounds,
as for the three tiers above, and a run may name it only where the file declares it. Any other configuration refuses
`--resource-tier very-heavy` with exit `2`. See [optional very-heavy tier](./configuration.md#optional-very-heavy-tier).

The minimum is the admission floor. When the FIFO head fits, HIPPO grants the largest vector up to the tier maximum that
is safe at that instant. The allocation is fixed for the payload lifetime, so a lighter period cannot silently enlarge
an existing job and a pressured period cannot resize it underneath the build tool.

The recommended workstation pool is 8 CPU and 16 GiB, with two base owners. A third owner is a burst slot, not
guaranteed capacity: it opens only after the configured healthy-evidence gate and closes to new work whenever live
pressure is not normal. All repositories may enqueue one plan at once; the pool deliberately admits only the safe subset
and keeps the rest visible in FIFO order.

## Swap allowance

With `coordination.countSwap` set to `true` on a schema-3 Linux host, HIPPO counts unused swap as memory, up to an
allowance. The allowance is the effective memory limit rounded up to a whole GiB, or the swap total when that is
smaller. Swap in use is subtracted from the allowance, and the remainder is the headroom. The headroom is added to
available memory before every memory threshold reads it: admission, the memory states, shedding, and the emergency
floor. Reserves and the raw evidence are unchanged, so `availableMemoryBytes` in the output stays the raw reading.

| Condition                                       | Effect                                                    |
| ----------------------------------------------- | --------------------------------------------------------- |
| Swap in use is at or below the allowance        | Headroom counts; the PSI warning band does not            |
| Swap in use is above the allowance              | No headroom counts; `swap-over-allowance` is reported     |
| Memory PSI is readable and the allowance is set | The swap-out rate is not assessed; PSI decides            |
| Memory PSI is unreadable                        | The swap-out rate rules apply as they do without counting |
| Critical PSI                                    | Critical whatever the swap                                |
| macOS, no swap, or swap unreadable              | No allowance; behaviour is identical to counting off      |

`swap-over-allowance` is an advisory. It never changes the state, never starts a grace timer, and never sheds work for
swap alone. The first time a run sees it, the run writes one line to standard error:
`HIPPO warning: swap use exceeds its allowance; not shedding for swap alone.`

The swap allowance enters the reservation pool. See [Reservation capacity](#reservation-capacity). The schema-3 tier
minimums are checked against that pool, so a tier may need the allowance to be planned.

Do not enable counting on zram-backed swap: zram is carved from RAM, so the same memory would count twice. Counting does
not change promotion: a third owner still needs zero swap-outs over its window.

## RAM-proportional thresholds

With `coordination.memoryPolicy` set on a schema-3 host, the warning fires while available memory is below the larger of
`warningPercent` of the effective memory limit and `warningFloorMiB`, and the critical level follows the same shape with
the critical keys. Physical memory stands in for an unset limit. Each key is optional, and a key the block omits keeps
its legacy fixed threshold from the table above. The warning percent also governs the macOS degraded-admission window: a
stable warning admits degraded work only while every sample holds the proportional warning floor.

HIPPO ships no production percents or floors beyond the legacy fixed thresholds. Derive every value from host sampler
data before relying on it; see the [calibration note](configuration.md#ram-proportional-admission-thresholds).

## Swap gate

With `coordination.swapUsedMaxMultiple` set on a schema-3 host, the swap-out rate rules are waived while readable swap
in use fits within that multiple of physical memory:

- Swap use within the multiple: `swap-warning` and `swap-critical` never fire.
- Swap use above the multiple: the swap-out rate rules apply unchanged.
- Unreadable swap use, or no RAM figure: the swap-out rate rules apply unchanged.
- Any pressure, PSI, compressor, OOM, disk, CPU, or critical state: decided exactly as without the setting.

The waiver covers only the byte-based swap reasons. Pressure levels (including level 4), the PSI bands, compressor
failure, OOM counters, disk, and CPU rules stay fully in force, and a waived host still reports `swap-over-allowance`
while counting is on and swap in use passes the allowance.

## Swap-in-use warning

With `coordination.swapUsedWarningMiB` set on a schema-3 host, readable swap in use strictly above that many MiB is a
`warning` candidate with reason `memory-swap`:

- Swap in use above the value: a `warning` candidate. The most severe candidate wins, as it does today, so critical
  pressure stays critical.
- Swap in use exactly at the value, or under it: no change.
- Unreadable swap use: no change. An unreadable value never warns.
- The key absent: the legacy rules, unchanged.

The state is an ordinary `warning`, so the existing machinery applies: admission needs `normal`, and a running
`ephemeral` child is shed after its grace, as
[host pressure remains authoritative](#host-pressure-remains-authoritative) describes. On macOS the existing degraded
admission window for a stable `warning` does not look at this candidate and behaves as it did for any other warning.
Among equal-severity candidates the earlier one names the reason, so `memory-swap` names the reason unless an earlier
`warning` candidate names it: `disk-warning`, `memory-warning` or `memory-psi`, or `swap-warning`. The reason
`memory-swap` is a free string and not an exit-code reason. The swap gate and the swap allowance are separate: they
waive and count swap, and this key only raises a state. See the
[configuration reference](configuration.md#swap-in-use-warning).

## Reservation capacity

Reservation capacity in each dimension is:

- **CPU** — the host's available parallelism, every CPU, lowered only by `maxCpu` when that is set
- **Memory** — effective memory, minus the resolved profile's memory reserve; with swap counting on, plus the swap
  allowance before the reserve is taken away. `maxMemoryMiB`, when set, still caps the result.

Optional schema-2, or required schema-3, `maxCpu` and `maxMemoryMiB` caps tighten either dimension further.

Both dimensions must fit _together_, using checked subtraction, so integer overflow cannot turn an exhausted vector into
an admission.

Worked example from a 12-core host with 32 GiB of memory on the `balanced` profile, captured while one owner was live.
An idle root reports zero capacity until an owner registers:

```console
$ hippo status --config reservation.json --json --disk-path . | ...
"coordination":{"schemaVersion":5,"mode":"reservation","capacity":{"cpu":12,"memoryBytes":30064771072},...
```

`12` is the host's 12 available parallelism, every CPU it has. `30064771072` is 28 GiB — 32 GiB effective memory minus
the 4 GiB balanced reserve. The automatic `balanced` share of that is one quarter, rounded up:

```console
$ hippo run --config reservation.json --disk-path . \
    -- sh -c 'echo "cpu=$HIPPO_CONCURRENCY mem=$HIPPO_RESERVED_MEMORY_BYTES"'
cpu=3 mem=7516192768
```

`7516192768` is exactly 7 GiB, one quarter of 28 GiB. CPU 3 is a quarter of 12 rounded up, so four automatic owners fit
exactly in 12 CPU and a fifth waits.

An explicit `--reserve-cpu` / `--reserve-memory-mib` may be smaller than the automatic share but never below one CPU or
256 MiB.

Under schema 3, explicit values must remain inside the chosen tier. Prefer the tier defaults unless a known tool needs a
narrower fixed vector.

## Host pressure remains authoritative

Fitting the reservation vector is necessary but not sufficient. After a vector fits, host pressure thresholds still
govern, and an owner admitted legitimately can be shed:

- **Critical pressure** sheds at once.
- **Warning pressure** sheds once it outlasts the guarded child's class grace — 10 s for `ephemeral`, 30 s for `service`
  — counted from the first warning sample and reset by any normal one (`internal/application/run.go`). For a running
  `ephemeral` child whose profile may use [degraded admission](#degraded-admission-on-macos), a warning that would admit
  degraded work does not count toward it, however that child was admitted. Any other warning still counts — one that
  grows swap-outs or the compressor payload past their thresholds, leaves less than the warning-admission memory, or
  fails another check below — as do critical pressure and a disk below its warning reserve, and `service` children are
  not spared. The guard reports, for example, `HIPPO shedding ephemeral child after memory-warning.` and exits `124`
  naming `hippo.limit.pressure-shed`, or `hippo.limit.storage-blocked` when the warning is `disk-warning`.

Outside reservation coordination a `transactional` guard is never shed. Under reservation coordination either trigger
starts one victim selection, which picks ephemeral and then service work and reaches transactional work only at the
emergency described below.

The recommended schema-3 emergency floor is 6 GiB available memory. Ordinary shedding protects transactional work. At
the emergency floor, or equivalent critical non-storage pressure, transactional work becomes the last eligible victim
after ephemeral and service work. HIPPO writes a `started-safety-stop` receipt with reason `emergency-pressure`, records
the lifetime outcome `emergency-safety-stop`, and never auto-retries that payload.

## Degraded admission on macOS

**Ephemeral** work of the built-in `balanced` profile, or of a configured profile whose `extends` lineage reaches
`balanced`, may admit on Darwin after a full stable warning window when 25% of effective memory — clamped to 4–8 GiB —
remains available and the CPU, disk, OOM, swap-out, and compressor-growth checks are all safe. A profile that extends
`constrained` or `minimal` never uses this path; `status --json` reports `profile.degradedAdmission` for the resolved
profile.

Under schema-1 exclusive coordination this degraded path forces canonical concurrency and every consumer-selected
mapping to `1`; under reservation coordination the child keeps its reservation allocation. Either way it announces
itself:

```console
$ hippo run --disk-path . -- sh -c 'sleep 10'
HIPPO admitting ephemeral child under stable macOS warning pressure with concurrency 1.
```

Services, profiles outside `balanced`'s lineage (including a `constrained` or `minimal` fallback), Linux PSI,
transactional work, and releases cannot use this path.

## Supported evidence

| Platform | `capabilities` in every sample              |
| -------- | ------------------------------------------- |
| macOS    | `["compressor", "memory-pressure", "swap"]` |
| Linux    | `["cgroup-v2", "memory-psi"]`               |

The array is fixed per platform (`internal/adapters/host/collector_darwin.go` and
`internal/adapters/host/collector_linux.go`). It names the evidence the collector reads, not what a particular host
supplied: a Linux sample says `memory-psi` even when no pressure file was readable.

What a host could not supply shows in the readings instead. On Linux, `memoryPsiSomeAvg10` and `memoryPsiFullAvg10` are
omitted when neither the cgroup's `memory.pressure` nor `/proc/pressure/memory` parses, while `oomEvents` and
`oomKillEvents` are always present and read `0` when `memory.events` is unreadable. On macOS a reading the system did
not return, such as swap usage or CPU utilization, is `null`, and the Linux pressure fields are omitted. No unavailable
reading is guessed.

## Related

- [JSON schemas](./json-schemas.md)
- [The reservation model](../explanation/reservation-model.md)
- [Configuration](./configuration.md)
