Feature: Resource-aware admission
  Repository work adapts to the effective capacity exposed by macOS or Linux.

  # Exemption(e2e): requires synthetic samples that cannot be injected through the compiled binary; alternative-proof: test:unit / Healthy consecutive samples admit work
  @e2e-exempt
  Scenario: Healthy consecutive samples admit work
    Given three healthy host samples
    When development admission is assessed
    Then the work is admitted

  # Exemption(e2e): requires synthetic samples that cannot be injected through the compiled binary; alternative-proof: test:unit / Stable macOS warning admits degraded work
  @e2e-exempt
  Scenario: Stable macOS warning admits degraded work
    Given a full stable Darwin warning window with safe headroom
    When development admission is assessed
    Then ephemeral work is admitted with concurrency one

  # Exemption(e2e): requires synthetic compressor counters that cannot be injected through the compiled binary; alternative-proof: test:unit / Growing pressure defers degraded work
  @e2e-exempt
  Scenario: Growing pressure defers degraded work
    Given Darwin warning samples with excessive compressor growth
    When development admission is assessed
    Then degraded work is deferred

  # Exemption(e2e): requires synthetic samples that cannot be injected through the compiled binary; alternative-proof: test:unit / Strict work never uses degraded admission
  @e2e-exempt
  Scenario: Strict work never uses degraded admission
    Given stable Darwin warning samples for a transactional task
    When development admission is assessed
    Then degraded work is deferred

  # Exemption(e2e): requires synthetic samples that cannot be injected through the compiled binary; alternative-proof: test:unit / A configured profile derived from balanced admits degraded work
  @e2e-exempt
  Scenario: A configured profile derived from balanced admits degraded work
    Given a configuration whose default profile extends balanced
    And a full stable Darwin warning window with safe headroom
    When the guard runs ephemeral work under that configuration
    Then the guard admits the child at concurrency one and says so

  # Exemption(e2e): requires synthetic samples that cannot be injected through the compiled binary; alternative-proof: test:unit / A configured profile outside balanced's lineage never uses degraded admission
  @e2e-exempt
  Scenario: A configured profile outside balanced's lineage never uses degraded admission
    Given a configuration whose default profile extends constrained
    And a full stable Darwin warning window with safe headroom
    When the guard runs ephemeral work under that configuration
    Then the guard defers the work naming hippo.limit.capacity-deferred

  # Exemption(e2e): requires synthetic host capacity that cannot be injected through the compiled binary; alternative-proof: test:unit / Balanced work falls back on a small runner
  @e2e-exempt
  Scenario: Balanced work falls back on a small runner
    Given a healthy 5 GiB runner without swap
    When development admission is assessed
    Then the constrained profile is selected

  # Exemption(e2e): requires synthetic host capacity that cannot be injected through the compiled binary; alternative-proof: test:unit / The last-resort floor follows the minimal lineage
  @e2e-exempt
  Scenario Outline: The last-resort floor follows the minimal lineage
    Given a healthy 1 GiB machine without swap and <configuration>
    When development admission is assessed
    Then <result>

    Examples:
      | configuration                                                | result                                                  |
      | no configuration                                             | the minimal profile is selected with concurrency one    |
      | a default profile extending minimal                          | the configured profile is selected with concurrency one |
      | a default profile extending minimal, falling back to minimal | the minimal profile is selected with concurrency one    |
      | a profile extending constrained, no fallback                 | exit 125 names hippo.policy.replan-required             |

  # Exemption(e2e): requires synthetic disk evidence that cannot be injected through the compiled binary; alternative-proof: test:unit / Exhausted storage requires cleanup
  @e2e-exempt
  Scenario: Exhausted storage requires cleanup
    Given a host sample below the 256 MiB disk floor
    When development admission is assessed
    Then admission is storage blocked with exit 124 naming hippo.limit.storage-blocked

  # Exemption(e2e): requires synthetic swap counters that cannot be injected through the compiled binary; alternative-proof: test:unit / Swap-out growth is normalized to the policy window
  @e2e-exempt
  Scenario: Swap-out growth is normalized to the policy window
    Given swap-outs grow by 128 MiB over 15 seconds
    When development pressure is assessed
    Then the state is warning because of swap pressure

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Swap headroom counts as memory while the host is within its allowance
  @e2e-exempt
  Scenario: Swap headroom counts as memory while the host is within its allowance
    Given a Linux host with 4 GiB of memory and 64 MiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    And swap counting is on
    When development pressure is assessed
    Then the resource state is normal with reason "normal"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Without swap counting the same host is critical on memory
  @e2e-exempt
  Scenario: Without swap counting the same host is critical on memory
    Given a Linux host with 4 GiB of memory and 64 MiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    When development pressure is assessed
    Then the resource state is critical with reason "memory-critical"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Swap use beyond the allowance is reported without changing the state
  @e2e-exempt
  Scenario: Swap use beyond the allowance is reported without changing the state
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which 5 GiB is in use
    And swap counting is on
    When development pressure is assessed
    Then the resource state is normal with reason "normal"
    And the advisory "swap-over-allowance" is reported

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Critical memory pressure stays critical within the allowance
  @e2e-exempt
  Scenario: Critical memory pressure stays critical within the allowance
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    And memory PSI some average is 25 percent
    And swap counting is on
    When development pressure is assessed
    Then the resource state is critical with reason "memory-psi"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / The memory PSI warning band counts only beyond the swap allowance
  @e2e-exempt
  Scenario Outline: The memory PSI warning band counts only beyond the swap allowance
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which <used> is in use
    And memory PSI some average is 10 percent
    And swap counting is on
    When development pressure is assessed
    Then the resource state is <state> with reason "<reason>"

    Examples:
      | used  | state   | reason     |
      | 1 GiB | normal  | normal     |
      | 5 GiB | warning | memory-psi |

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Swap-out growth is left to memory PSI while counting is on
  @e2e-exempt
  Scenario: Swap-out growth is left to memory PSI while counting is on
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    And swap-outs grow by 128 MiB over 15 seconds on that host
    And memory PSI some average is 0 percent
    And swap counting is on
    When development pressure is assessed
    Then the resource state is normal with reason "normal"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / A RAM-proportional warning fires below the percent threshold
  @e2e-exempt
  Scenario: A RAM-proportional warning fires below the percent threshold
    Given a Linux host with 16 GiB of memory and 3 GiB of available memory
    And the warning memory threshold is 25 percent of memory
    When development pressure is assessed
    Then the resource state is warning with reason "memory-warning"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / A RAM-proportional warning honors its floor
  @e2e-exempt
  Scenario Outline: A RAM-proportional warning honors its floor
    Given a Linux host with 16 GiB of memory and <available> of available memory
    And the warning memory threshold is 25 percent of memory
    And the warning memory floor is 5 GiB
    When development pressure is assessed
    Then the resource state is <state> with reason "<reason>"

    Examples:
      | available | state   | reason         |
      | 4 GiB     | warning | memory-warning |
      | 6 GiB     | normal  | normal         |

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / A RAM-proportional critical fires above the fixed critical floor
  @e2e-exempt
  Scenario: A RAM-proportional critical fires above the fixed critical floor
    Given a Linux host with 16 GiB of memory and 2 GiB of available memory
    And the critical memory threshold is 15 percent of memory
    When development pressure is assessed
    Then the resource state is critical with reason "memory-critical"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Swap-out pressure within the swap multiple is waived
  @e2e-exempt
  Scenario Outline: Swap-out pressure within the swap multiple is waived
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which <used> is in use
    And swap-outs grow by 128 MiB over 15 seconds on that host
    And swap use within <multiple> times physical memory is allowed
    When development pressure is assessed
    Then the resource state is <state> with reason "<reason>"

    Examples:
      | used  | multiple | state   | reason       |
      | 1 GiB | 2        | normal  | normal       |
      | 4 GiB | 1        | normal  | normal       |
      | 5 GiB | 1        | warning | swap-warning |

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / The swap multiple never waives critical memory pressure
  @e2e-exempt
  Scenario: The swap multiple never waives critical memory pressure
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    And memory PSI some average is 25 percent
    And swap use within 2 times physical memory is allowed
    When development pressure is assessed
    Then the resource state is critical with reason "memory-psi"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / The swap multiple keeps the over-allowance advisory
  @e2e-exempt
  Scenario: The swap multiple keeps the over-allowance advisory
    Given a Linux host with 4 GiB of memory and 3 GiB of available memory
    And that host has 8 GiB of swap of which 5 GiB is in use
    And swap-outs grow by 128 MiB over 15 seconds on that host
    And swap counting is on
    And swap use within 2 times physical memory is allowed
    When development pressure is assessed
    Then the resource state is normal with reason "normal"
    And the advisory "swap-over-allowance" is reported

  # Exemption(e2e): requires synthetic compressor counters that cannot be injected through the compiled binary; alternative-proof: test:unit / Compressor growth requires both payload and growth
  @e2e-exempt
  Scenario: Compressor growth requires both payload and growth
    Given compressor payload is 12 GiB and grows 1 GiB over 15 seconds
    When development pressure is assessed
    Then the state is warning because of compressor pressure

  # Exemption(e2e): requires a synthetic capacity mismatch that cannot be injected through the compiled binary; alternative-proof: test:unit / A strict transaction does not silently downgrade
  @e2e-exempt
  Scenario: A strict transaction does not silently downgrade
    Given a strict transactional task that does not fit its requested profile
    When development admission is assessed
    Then admission requires replanning with exit 125 naming hippo.policy.replan-required

  Scenario Outline: Unreadable host evidence names its own reason
    Given host evidence that HIPPO cannot read
    When <command> is requested against that host
    Then it exits 125 naming hippo.host.unreadable and no child starts

    Examples:
      | command       |
      | status        |
      | run           |
      | release check |

  # Exemption(e2e): requires injected host evidence that becomes unreadable only after the child has started; alternative-proof: test:unit / A host lost after launch stays a supervision failure
  @e2e-exempt
  Scenario: A host lost after launch stays a supervision failure
    Given an admitted child whose host evidence becomes unreadable while it runs
    When the guard samples the host after launch
    Then it exits 125 naming hippo.supervision.failed after the child started

  # Behaviour: HI-CFG-011
  Scenario: A schema-2 file that names countSwap is refused at load
    Given the compiled HIPPO binary
    And a schema two configuration file that names countSwap
    When JSON status is requested with that configuration file
    Then it exits 125 naming hippo.config.unreadable

  # Behaviour: HI-CFG-013
  Scenario Outline: A memoryPolicy percent outside 0 to 100 or a negative floor is refused at load
    Given the compiled HIPPO binary
    And a schema three configuration whose memoryPolicy sets <setting>
    When JSON status is requested with that configuration file
    Then it exits 125 naming hippo.config.unreadable

    Examples:
      | setting             |
      | warningPercent 0    |
      | criticalPercent 101 |
      | warningFloorMiB -1  |

  # Behaviour: HI-CFG-015
  Scenario Outline: A swapUsedMaxMultiple that is not positive is refused at load
    Given the compiled HIPPO binary
    And a schema three configuration whose swapUsedMaxMultiple is <multiple>
    When JSON status is requested with that configuration file
    Then it exits 125 naming hippo.config.unreadable

    Examples:
      | multiple |
      | 0        |
      | -1       |

  # Behaviour: HI-CFG-017
  Scenario: A profile that weakens an immutable safety floor is refused at load
    Given the compiled HIPPO binary
    And a configuration whose custom profile sets memoryReserveMinMiB to 64
    When JSON status is requested with that configuration file
    Then it exits 125 naming hippo.config.unreadable

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Swap in use above the declared value is a warning
  @e2e-exempt
  Scenario: Swap in use above the declared value is a warning
    Given a Linux host with 7618 MiB of memory and 6 GiB of available memory
    And that host has 18431 MiB of swap of which 12289 MiB is in use
    And coordination.swapUsedWarningMiB is 12288
    When development pressure is assessed
    Then the resource state is warning with reason "memory-swap"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Swap in use exactly at the declared value is normal
  @e2e-exempt
  Scenario: Swap in use exactly at the declared value is normal
    Given a Linux host with 7618 MiB of memory and 6 GiB of available memory
    And that host has 18431 MiB of swap of which 12288 MiB is in use
    And coordination.swapUsedWarningMiB is 12288
    When development pressure is assessed
    Then the resource state is normal with reason "normal"

  # Exemption(e2e): a compiled binary reads the real host, so its samples, counters, and timing cannot be set to a chosen value; alternative-proof: test:unit / Without the key, deep swap is not a state
  @e2e-exempt
  Scenario: Without the key, deep swap is not a state
    Given a Linux host with 7618 MiB of memory and 6 GiB of available memory
    And that host has 18431 MiB of swap of which 18000 MiB is in use
    And coordination.swapUsedWarningMiB is absent
    When development pressure is assessed
    Then the resource state is normal with reason "normal"

  # Behaviour: HI-CFG-023
  Scenario Outline: A swapUsedWarningMiB that is not positive is refused at load
    Given the compiled HIPPO binary
    And a schema three configuration whose swapUsedWarningMiB is <value>
    When JSON status is requested with that configuration file
    Then it exits 125 naming hippo.config.unreadable

    Examples:
      | value |
      | 0     |
      | -1    |

  # Behaviour: HI-CFG-024
  Scenario: A swapUsedWarningMiB in a schema two file is refused at load
    Given the compiled HIPPO binary
    And a schema two configuration file that names swapUsedWarningMiB
    When JSON status is requested with that configuration file
    Then it exits 125 naming hippo.config.unreadable with "requires schema 3"
