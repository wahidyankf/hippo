# Configuration

HIPPO's configuration file is optional, machine-local, and never committed. Without one, HIPPO runs in schema-1
exclusive coordination.

## Precedence

Strongest first:

1. `--config <path>`
2. `HIPPO_CONFIG`
3. `HIPPO_DEFAULT_CONFIG` — set by the `./hippo` bootstrap to the repository-local `hippo.local.json`
4. `hippo.local.json` in the process's current directory — not `--cwd` — when none of the above is set

The first source that is set wins, and no later one is consulted. A missing file named by `--config` or `HIPPO_CONFIG`
fails with `hippo.config.unreadable` (exit `125`); a missing file at 3 or 4 falls back to the no-config default. The
bootstrap always sets `HIPPO_DEFAULT_CONFIG`, so 4 applies only to a binary started directly, such as a release binary:
started in a directory that holds `hippo.local.json`, it loads that file without being asked.

Start from [`hippo.local.json.example`](../../hippo.local.json.example) and copy it to the ignored path
`hippo.local.json`.

## Schema versions

| `schemaVersion` | Coordination mode | Notes                                                                  |
| --------------- | ----------------- | ---------------------------------------------------------------------- |
| `1`             | `exclusive`       | Retains v0.3.1 semantics. This is also the no-config default.          |
| `2`             | `reservation`     | Shared CPU-and-memory reservation ledger                               |
| `3`             | `reservation`     | Adaptive tiers, labeled FIFO admission, and evidence-gated owner burst |

Retaining a schema-1 file is a deliberate choice of the older mode, not an oversight. Any other `schemaVersion` is
rejected.

## Adaptive schema 3

Schema 3 is intentionally explicit. All pool, owner, promotion, emergency, and tier fields are required so a partially
copied machine policy fails closed.

```json
{
  "schemaVersion": 3,
  "coordination": {
    "mode": "reservation",
    "maxCpu": 8,
    "maxMemoryMiB": 16384,
    "baseActiveOwners": 2,
    "maxActiveOwners": 3,
    "emergencyAvailableMemoryMiB": 6144,
    "promotion": {
      "completedRuns": 25,
      "minimumSources": 3,
      "minimumAvailableMemoryMiB": 10240,
      "maximumCpuP95Percent": 75
    },
    "tiers": {
      "light": {
        "minimumCpu": 1,
        "maximumCpu": 2,
        "minimumMemoryMiB": 1024,
        "maximumMemoryMiB": 2048,
        "queueDeadline": "30m"
      },
      "standard": {
        "minimumCpu": 2,
        "maximumCpu": 4,
        "minimumMemoryMiB": 3072,
        "maximumMemoryMiB": 6144,
        "queueDeadline": "90m"
      },
      "heavy": {
        "minimumCpu": 4,
        "maximumCpu": 8,
        "minimumMemoryMiB": 8192,
        "maximumMemoryMiB": 16384,
        "queueDeadline": "4h"
      }
    }
  }
}
```

The third owner opens only when the newest 25 overlapping completed runs include at least three sources and every run
stayed at or above 10 GiB available memory, at or below 75% CPU p95, at normal memory pressure, without swap-out or
shedding. Current non-normal pressure closes that optional slot immediately for new admissions; it does not kill an
already admitted owner.

Every schema-3 `run` must select `--resource-tier`. Queue deadlines come from the tier, so combining schema 3 with
`--wait-for-admission` is rejected; under schema 2 the flag is rejected beside `--resource-tier` too, and schema 1
rejects it because it has no FIFO queue to bound. Upgrade every consumer first and let schema-2 owners and waiters drain
before activating schema 3; a schema-3 launch returns protocol-mismatch exit `125` naming
`hippo.coordination.protocol-mismatch` before enqueue or child launch when a mixed legacy ledger remains.

The optional `very-heavy` tier needs the same care, with a sharper edge. A v0.10.0 binary refuses a file that declares
`very-heavy` with exit `125` naming `hippo.config.unreadable` and "schema 3 contains an unknown resource tier". So does
every schema-3 release from v0.8.0. A v0.6.0 to v0.7.2 binary refuses it with exit `78` (replan required) and the same
message without the reason name, and a binary before v0.6.0 refuses any schema-3 file. Each refusal stops every guarded
command which loads the file on that binary. Repin every consumer on the machine first, check each with
`hippo version --json`, and only then add the block. To roll back, delete the block; the file then loads on every binary
again.

## Optional very-heavy tier

A schema-3 file may declare a fourth tier, `very-heavy`, as a last resort. It is optional: a file without it loads
exactly as before, and a run may name `--resource-tier very-heavy` only where the file declares it. HIPPO compiles no
bounds for this tier, so its values come only from the file. They are checked like the required tiers: the bounds must
fit inside the pool, and the queue deadline must parse as a positive duration. Its bounds need not order against
`heavy`.

Declare it as a sibling of the three required tiers under `tiers`:

```json
"very-heavy": {
  "minimumCpu": 4,
  "maximumCpu": 6,
  "minimumMemoryMiB": 6144,
  "maximumMemoryMiB": 10240,
  "queueDeadline": "4h"
}
```

A declared tier that is `null`, `{}`, or outside the pool refuses the whole file with exit `125`. A key spelled
`very_heavy` is refused as an unknown tier. A run that names `very-heavy` where the file does not declare it exits `2`
naming `hippo.args.invalid`, before any child starts.

## Minimal reservation configuration

```json
{
  "schemaVersion": 2,
  "coordination": {
    "mode": "reservation"
  }
}
```

## `coordination`

| Field                  | Type    | Constraint                                                     |
| ---------------------- | ------- | -------------------------------------------------------------- |
| `mode`                 | string  | Omitted, empty, or `"reservation"`; any other value is refused |
| `maxCpu`               | integer | Nonnegative. `0` means all host CPUs; see below                |
| `maxMemoryMiB`         | integer | Nonnegative. If set, must be at least `256`                    |
| `maxActiveOwners`      | integer | Nonnegative, at most `20`. `0` means the default of 20         |
| `automaticOwnerShares` | object  | Profile name → share count, each between `1` and `20`          |
| `countSwap`            | boolean | Schema 3 only. `false` or omitted: swap is not counted         |
| `memoryPolicy`         | object  | Schema 3 only. Omitted: the legacy fixed memory thresholds     |
| `swapUsedMaxMultiple`  | number  | Schema 3 only. Omitted: the legacy swap-out rules              |
| `swapUsedWarningMiB`   | integer | Schema 3 only, added in v0.14.0. At least `1`. Omitted: off    |

`maxCpu` is the most CPUs HIPPO may allocate. `0`, or any value at or above the host's CPU count, leaves every CPU
available. A Mac owner who wants one CPU kept for the desktop sets it to the core count minus one, for example `11` on a
12-core machine.

These fields may only _tighten_ safety. `maxMemoryMiB` below 256 and `maxActiveOwners` above 20 are rejected at load
time with exit `125` naming `hippo.config.unreadable`, so a local file cannot weaken the compiled floors.

`mode` is closed. Under schemas 2 and 3 any value other than empty or `"reservation"` is refused at load, `"exclusive"`
and `"adaptive"` included, with exit `125` naming `hippo.config.unreadable`. Schema 1 takes no `coordination` object at
all, so a schema-1 file that carries one, `mode` or not, is refused the same way.

Schema 3 additionally requires positive `maxCpu`, `maxMemoryMiB`, `baseActiveOwners`, and `maxActiveOwners`; the
`light`, `standard`, and `heavy` tiers; a positive deadline per tier; and minimum/maximum vectors that fit inside the
pool. It may also declare the optional `very-heavy` tier, described below. Any other tier name is refused.

```console
$ hippo status --config weakened.json --disk-path .
hippo: [hippo.config.unreadable] resource configuration: maximum memory weakens the immutable 256 MiB floor
$ echo $?
125

$ hippo status --config too-many-owners.json --disk-path .
hippo: [hippo.config.unreadable] resource configuration: maxActiveOwners cannot exceed 20
$ echo $?
125
```

Default automatic owner shares divide capacity between four, two, and one owner:

| Profile       | Automatic owners |
| ------------- | ---------------- |
| `balanced`    | 4                |
| `constrained` | 2                |
| `minimal`     | 1                |

### The shared-root owner limit

Within one shared state root, every live owner and every queued waiter contributes its own configured `maxActiveOwners`.
HIPPO uses the **minimum** of those contributions until the contributing participant exits or times out, and resets the
effective limit when the ledger becomes idle. A single strict repository therefore tightens the whole host, and cannot
be loosened by a permissive peer.

## Swap counting

`coordination.countSwap` lets a Linux host count its unused swap as memory. It is optional and defaults to `false`.
Schema 3 only: a schema-2 file that names it is refused at load with exit `125` naming `hippo.config.unreadable`.

```json
"coordination": {
  "countSwap": true
}
```

The swap allowance is the effective memory limit rounded up to a whole GiB, or the swap total when that is smaller;
physical RAM stands in when no limit is set. It is zero where swap is unavailable or unreadable, and on macOS, where the
setting does nothing. HIPPO does not yet apply a finite cgroup `memory.swap.max`, so the allowance may exceed what that
cgroup allows. While swap in use stays within the allowance, the unused part counts as memory for admission, the
reservation pool, shedding, and the emergency floor. The pool grows by the allowance, and `maxMemoryMiB` still caps it.
Critical PSI is critical whatever the swap. See [resource policy](resource-policy.md#swap-allowance).

Do not enable it on zram-backed swap. zram is carved from RAM, so counting it counts the same memory twice.

**Rollout order.** Every binary that reads the file must be `v0.11.0` or later before the key is added. An older binary
refuses the whole file on every command that loads configuration. A v0.8.0 to v0.10.0 binary exits `125` with
`json: unknown field "countSwap"`, and a v0.6.0 to v0.7.2 binary exits `78` instead. Repin every consumer first, check
each with `hippo version --json`, then add `countSwap` to that machine's file. Rollback is deleting the key. A file that
omits it loads and behaves as before.

## RAM-proportional admission thresholds

`coordination.memoryPolicy` lets a schema-3 file replace the fixed warning and critical memory thresholds with shares of
RAM. It is optional and defaults to the legacy behavior. A schema-2 file that names it is refused at load with exit
`125` naming `hippo.config.unreadable`.

```json
"coordination": {
  "memoryPolicy": {
    "warningPercent": 25,
    "criticalPercent": 5,
    "warningFloorMiB": 5120,
    "criticalFloorMiB": 1024
  },
  "swapUsedMaxMultiple": 2
}
```

Each key is optional. A named percent must be above `0` and at most `100`, and reads as that share of the effective
memory limit, with physical memory standing in for an unset limit. A named floor must be nonnegative, reads in MiB, and
lifts the percent: the warning fires while available memory is below the larger of `warningPercent` of the limit and
`warningFloorMiB`, and the critical level follows the same shape. A field the block omits keeps its legacy fixed
threshold. The warning percent also governs the macOS degraded-admission window. See
[resource policy](resource-policy.md#ram-proportional-thresholds).

`coordination.swapUsedMaxMultiple` is the per-machine swap gate. While readable swap in use fits within that multiple of
physical memory, the byte-based swap reasons (`swap-warning` and `swap-critical`) are waived. The multiple must be
positive when present. Pressure levels, PSI bands, compressor failure, OOM counters, and the critical paths stay fully
in force, and swap in use above the allowance is still reported as `swap-over-allowance`. See
[swap gate](resource-policy.md#swap-gate).

**Rollout order.** Every binary that reads the file must be `v0.13.0` or later before either key is added. An older
binary refuses the whole file on every command that loads configuration: a v0.11.0 binary exits `125` with
`json: unknown field "memoryPolicy"`. Repin every consumer first, check each with `hippo version --json`, then add the
keys to that machine's file. Rollback is deleting the keys. A file that omits them loads and behaves as before.

**Calibration.** HIPPO ships no production percents or floors beyond the legacy fixed thresholds, and the values above
are examples only, not recommendations. Derive every percent and the multiple from host sampler data before relying on
them, and record the follow-up that does so.

## Swap-in-use warning

One optional key of a schema-3 file makes a machine report `warning` when swap is deep, which the legacy rules do not
do. It is absent by default, and a file that omits it behaves exactly as before. A schema-2 file that names it is
refused at load with exit `125`, naming `hippo.config.unreadable` and `requires schema 3`.

```json
"coordination": {
  "swapUsedWarningMiB": 12288
}
```

`coordination.swapUsedWarningMiB` is an integer count of MiB. While readable swap in use is strictly above it, the
resource state is at least `warning` with reason `memory-swap`. Swap in use exactly at the value does not fire, and swap
that cannot be read never fires. A value below `1` is refused at load with exit `125`, naming `hippo.config.unreadable`
and "must be positive". The candidate joins the other memory candidates, and the most severe one wins, so a `critical`
reading stays `critical`. Among candidates of equal severity the earlier one names the reason. So `memory-swap` names
the reason unless an earlier `warning` candidate names it: `disk-warning`, `memory-warning` or `memory-psi`, or
`swap-warning`. The state is `warning` either way. Because the state is `warning`, admission waits for `normal` and a
running ephemeral child is shed after the ephemeral grace with exit `124`, naming `hippo.limit.pressure-shed`. See
[resource policy](resource-policy.md#swap-in-use-warning).

**Rollout order.** Every binary that reads the file must be `v0.14.0` or later before the key is added. An older binary
refuses the whole file on every command that loads configuration: a v0.13.4 binary exits `125` with
`json: unknown field "swapUsedWarningMiB"`. Repin every consumer first, check each with `hippo version --json`, then add
the key to that machine's file. Rollback is deleting the key. A file that omits it loads and behaves as before.

**Calibration.** The `12288` above is an example, not a recommendation. Derive the value from the machine's own sampler
history before relying on it.

## `profiles`

Profile overrides tune the resolved envelope. A profile `extends` a built-in profile or another configured profile and
may set a `fallback`. On a macOS workstation, prefer the built-in `balanced` profile, or a profile that extends it, so
that ephemeral work can still run under a stable memory warning.

```json
{
  "schemaVersion": 2,
  "coordination": { "mode": "reservation" },
  "defaultProfile": "local-balanced",
  "profiles": {
    "local-balanced": {
      "extends": "balanced",
      "fallback": "constrained",
      "strict": false,
      "maxCpuUtilizationPercent": 80
    }
  }
}
```

A profile keeps what its `extends` lineage allows, beyond the fields it overrides.
[Degraded admission on macOS](./resource-policy.md#degraded-admission-on-macos) belongs to `balanced` and to every
profile whose lineage reaches it, so `local-balanced` above may use it. A profile that extends `constrained` or
`minimal` never does: under a stable macOS warning its ephemeral work waits for normal pressure and defers with `124`
naming `hippo.limit.capacity-deferred`, and a running ephemeral child of it is shed once that warning outlasts the class
grace. No field turns the path on or off. `status --json` reports whether the resolved profile may use it as
`profile.degradedAdmission`.

Lineage decides two more rules the same way. A profile whose lineage reaches `minimal` and that has no `fallback`, set
or inherited, is a [last-resort floor](./resource-policy.md#derived-thresholds): when it does not fit, ordinary work
still runs on it at relaxed memory and disk thresholds instead of failing for want of a fallback. And a profile that
`automaticOwnerShares` does not name takes the share of the profile it extends, so unless a profile in its lineage is
named it divides capacity as its lineage's built-in does: four owners for `balanced`, two for `constrained`, and one for
`minimal`.

| Field                        | Type    | Meaning                                                          |
| ---------------------------- | ------- | ---------------------------------------------------------------- |
| `extends`                    | string  | Built-in or configured profile this one derives from             |
| `fallback`                   | string  | Profile to resolve to when this one does not fit                 |
| `strict`                     | boolean | When true, no fallback is attempted; a misfit replans with `125` |
| `memoryReservePercent`       | number  | Share of effective memory held back                              |
| `memoryReserveMinMiB`        | integer | Lower clamp on the memory reserve. Never below 128 MiB           |
| `memoryReserveMaxMiB`        | integer | Upper clamp on the memory reserve                                |
| `noSwapMemoryReservePercent` | number  | Memory reserve when the host has no usable swap                  |
| `noSwapMemoryReserveMinMiB`  | integer | Lower clamp, no-swap case. Never below 256 MiB                   |
| `noSwapMemoryReserveMaxMiB`  | integer | Upper clamp, no-swap case                                        |
| `diskReservePercent`         | number  | Share of disk held back                                          |
| `diskReserveMinMiB`          | integer | Lower clamp on the disk reserve                                  |
| `diskReserveMaxMiB`          | integer | Upper clamp on the disk reserve                                  |
| `maxConcurrency`             | integer | Ceiling on canonical concurrency                                 |
| `maxCpuUtilizationPercent`   | number  | CPU utilization above which the profile does not fit             |

A profile override that weakens an immutable safety floor is rejected with `profile weakens immutable safety floors`.

## Configuration identity

Both `status --json` and lifetime summaries carry a `configHash` — the SHA-256 of the loaded configuration document. Two
owners reporting the same `configHash` loaded byte-identical configuration.

## Related

- [How to enable reservation coordination](../how-to/enable-reservation-coordination.md)
- [Resource policy](./resource-policy.md)
- [State root](./state-root.md)
