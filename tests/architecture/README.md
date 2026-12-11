# Architecture Checks

`go test -count=1 ./tests/architecture` verifies production imports across all platform files and exercises rejected
dependency fixtures. The checker reads Go syntax without executing any fixture.

`layers_test.go` gives every package in the module one hexagonal layer: domain, application, inbound or outbound
adapter, platform host seam, test kit, composition root, entry point, or test-only code. A package that matches no
placement fails the check, so a new package must be placed before it can land. The check then enforces the dependency
rule for each layer: the domain imports only the domain; the application imports the domain; an adapter imports the
application, the domain and the host seam, never another adapter; only the composition root and entry points wire
adapters together. Domain and application files may not import host capabilities such as `os` or `syscall`, and
their production files may not read the real clock. `layers_rules_test.go` proves each rule with a synthetic import
that must be rejected.
