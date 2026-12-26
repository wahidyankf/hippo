# Semgrep Rule Tests

One test file per rule, named after the rule's id, with `ruleid` and `ok` annotations. These files are intentionally
insecure, so the scan skips this directory, as the `.semgrepignore` file at the repository root records. Run them with
the `semgrep-rule-tests` gate.
