# Architecture Checks

`go test -count=1 ./tests/architecture` verifies production imports across all platform files and exercises rejected
dependency fixtures. The checker reads Go syntax without executing any fixture.

`layers_test.go` gives every package in the module one hexagonal layer: domain, application, inbound or outbound
adapter, platform host seam, test kit, composition root, entry point, tool entry (`scripts/release-archive`), or
test-only code. A package that matches no placement fails the check, so a new package must be placed before it can land.
The check then enforces the dependency rule for each layer: the domain imports only the domain; the application imports
the domain; an adapter imports the application, the domain and the host seam, never another adapter; the test kit and
the tool entry import only the host seam; only the composition root and entry points wire adapters together. Domain and
application production files may not import host capabilities such as `os` or `syscall`, nor read the real clock; their
test files may. `layers_rules_test.go` proves each rule with a synthetic import that must be rejected.
