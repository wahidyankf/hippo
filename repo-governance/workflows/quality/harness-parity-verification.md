# Harness Parity Verification

Proving the roster still reconciles — and that the check would notice if it did not.

## The Check

```sh
./rhino harness adapters validate
```

It compares every committed adapter with the canonical sources without writing, and checks the tracked examples. It
reports no missing or stale agent adapter, because those are
[machine-local](../../conventions/coding-harness-contract/001-machine-local-adapters.md): generate them with
`./rhino harness adapters generate --local` before relying on them. A configuration with fewer than the required three
profiles is refused before validation.

## Proving the Check Works

A validator that never fails proves nothing. At least once per contract change, break one thing deliberately and confirm
the finding:

| Weakening                                   | Expected finding     |
| ------------------------------------------- | -------------------- |
| edit a committed skill adapter              | `divergent-adapter`  |
| copy canonical content into a skill adapter | `divergent-adapter`  |
| force-add a generated agent adapter         | `tracked-adapter`    |
| force-add `repo-config.local.yml`           | `tracked-local-file` |

Restore afterwards and confirm green.

## Prohibited Instruction Sources

The adapter validator does not scan arbitrary nested instruction filenames, so do not represent an adapter-validation
run as proof of that separate product-level prohibition.

## Narrowing

Validation is whole-roster only: every declared profile and committed artifact is compared in the same read-only run.

## When to Run It

On every contract change, and on every gate run: the check is a
[declared gate](../../development/software-quality-enforcement.md) on the `pull-request` surface.
