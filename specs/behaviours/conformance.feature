Feature: Generic consumer conformance
  A caller-supplied manifest verifies four HIPPO consumers without teaching HIPPO their identities.

  # Exemption(e2e): repository-owned manifest orchestration is outside the compiled HIPPO binary; alternative-proof: test:integration / Four manifest consumers preserve their checkout state
  @e2e-exempt
  Scenario: Four manifest consumers preserve their checkout state
    Given a strict manifest containing four temporary consumer checkouts
    When the generic consumer conformance harness runs
    Then identity coordination gate and unchanged-checkout assertions pass without compiled product defaults

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Checkout aliases cannot name one consumer twice
  @e2e-exempt
  Scenario: Checkout aliases cannot name one consumer twice
    Given four manifest consumers including absolute and symlink aliases of one checkout
    When the conformance manifest is validated
    Then canonical checkout identity is rejected without exposing its path

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / An empty raw conformance manifest input is rejected privately before it is used
  @e2e-exempt
  Scenario Outline: An empty raw conformance manifest input is rejected privately before it is used
    Given a conformance manifest <setup>
    When the raw manifest inputs are validated
    Then the empty <input> is rejected privately before <stage>

    Examples:
      | setup                                                    | input             | stage             |
      | with an empty raw HIPPO binary path                      | binary input      | path resolution   |
      | with an empty raw shared-root path                       | shared-root input | path resolution   |
      | inside a valid checkout with one empty raw consumer path | consumer path     | checkout commands |

  # Exemption(e2e): requires intentionally mutating temporary checkouts across failing manifest phases; alternative-proof: test:integration / Every checkout is reconciled after any command failure
  @e2e-exempt
  Scenario: Every checkout is reconciled after any command failure
    Given four clean consumers whose bootstrap coordination or gate command mutates a checkout and fails
    When each failure phase is exercised independently
    Then all checkouts were snapshotted before commands and every mutation is reported

  # Exemption(e2e): requires temporary checkout symlinks and inherited process environment control; alternative-proof: test:integration / Runtime inputs remain canonical across consumer commands
  @e2e-exempt
  Scenario: Runtime inputs remain canonical across consumer commands
    Given a manifest with relative inputs inherited HIPPO keys and retargetable checkout aliases
    When consumer commands inspect their working directory environment and frozen checkout identity
    Then only canonical manifest inputs are used and shared-root checkout aliases are rejected privately

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Consumer coordination never inherits the conformance caller session
  @e2e-exempt
  Scenario: Consumer coordination never inherits the conformance caller session
    Given the conformance caller has one live reservation session and one repository default config
    When four consumer commands inspect their base environment and independent owners establish overlapping sessions
    Then no consumer receives the caller token or default config and independent owners still exhaust real capacity

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A validated checkout directory cannot be replaced between phases
  @e2e-exempt
  Scenario: A validated checkout directory cannot be replaced between phases
    Given a bootstrap replaces its validated checkout directory with a clean checkout at the same path
    When a later gate would run in the replacement with the same commit and clean status
    Then conformance rejects the changed checkout identity before the gate and reconciles conservatively

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / The created shared root cannot be replaced between phases
  @e2e-exempt
  Scenario Outline: The created shared root cannot be replaced between phases
    Given a bootstrap replaces the created shared root with <replacement>
    When a later coordination command would use the replacement root
    Then conformance rejects the changed shared-root identity privately before the command starts

    Examples:
      | replacement     |
      | an empty directory |
      | a symlink          |
  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Cancellation waits for a leader-first descendant group before reconciliation
  @e2e-exempt
  Scenario: Cancellation waits for a leader-first descendant group before reconciliation
    Given a conformance leader that exits on TERM while its TERM-ignoring descendant writes a late checkout mutation
    When the conformance caller is cancelled
    Then the full owned command group retires before fresh-deadline reconciliation reports the late mutation boundedly

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Completed commands retire background descendants before reconciliation
  @e2e-exempt
  Scenario Outline: Completed commands retire background descendants before reconciliation
    Given a conformance leader that exits <leader_exit> while leaving a TERM-ignoring descendant to write a late checkout mutation
    When the leader exits before its descendant
    Then the full owned command group retires before the completed command is reconciled

    Examples:
      | leader_exit |
      | zero        |
      | nonzero     |

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Force-stop reap failure remains bounded
  @e2e-exempt
  Scenario: Force-stop reap failure remains bounded
    Given a cancelled conformance command whose force-stop reap cannot complete
    When cancellation reaches its post-kill observation deadline
    Then conformance returns a private bounded reap failure and still reconciles checkouts

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Verified binary cleanup failures are reported
  @e2e-exempt
  Scenario: Verified binary cleanup failures are reported
    Given a consumer makes verified binary storage temporarily unremovable
    When conformance completes command execution and checkout reconciliation
    Then cleanup failure joins the result without exposing the storage path

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Cancellation before a sequential command prevents its start
  @e2e-exempt
  Scenario: Cancellation before a sequential command prevents its start
    Given a bootstrap sequence cancelled after its first command
    When the next command reaches its start boundary
    Then the next command never starts and final identity and checkout reconciliation still run

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A verified HIPPO binary cannot change between command phases
  @e2e-exempt
  Scenario: A verified HIPPO binary cannot change between command phases
    Given a valid manifest whose bootstrap replaces the verified HIPPO binary identity
    When a later coordination or gate command would execute that binary
    Then conformance fails before changed bytes execute and still reconciles every checkout

  # Exemption(e2e): requires replacing a temporary executable after verification while a consumer command invokes the provided identity; alternative-proof: test:integration / Commands execute one pinned verified HIPPO identity
  @e2e-exempt
  Scenario: Commands execute one pinned verified HIPPO identity
    Given a valid HIPPO source that changes after command verification
    When the consumer invokes HIPPO through its provided environment
    Then only pinned verified bytes execute and the changed source is reported

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A consumer cannot replace its provided verified HIPPO binary between commands
  @e2e-exempt
  Scenario: A consumer cannot replace its provided verified HIPPO binary between commands
    Given a valid manifest whose bootstrap overwrites its provided HIPPO binary while the source stays unchanged
    When a later gate would execute the provided binary
    Then conformance rejects the changed pinned object before unverified bytes execute

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Concurrent consumers cannot replace a previously verified HIPPO binary
  @e2e-exempt
  Scenario: Concurrent consumers cannot replace a previously verified HIPPO binary
    Given one gate pauses after verification while another gate overwrites their provided HIPPO binary
    When the paused gate invokes its already-verified binary path
    Then only verified bytes execute and the replacement attempt remains observable

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Capacity skip never hides verified-binary integrity failures
  @e2e-exempt
  Scenario Outline: Capacity skip never hides verified-binary integrity failures
    Given an allow-capacity-skip coordination check that returns exit 124 with a new never-started receipt after <integrity_failure>
    When conformance classifies the joined coordination outcome
    Then the integrity failure remains fatal and private instead of being skipped

    Examples:
      | integrity_failure       |
      | pinned binary tamper    |
      | verified cleanup failure |

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A conformance manifest whose HIPPO binary is not a regular executable file is rejected without exposing its path
  @e2e-exempt
  Scenario Outline: A conformance manifest whose HIPPO binary is not a regular executable file is rejected without exposing its path
    Given a manifest whose HIPPO binary <identity>
    When conformance validates the binary identity
    Then validation rejects <subject>

    Examples:
      | identity                         | subject                                                |
      | identity is a FIFO               | the special file without blocking or exposing its path |
      | identity is a directory          | the directory without exposing its path                |
      | is a non-executable regular file | the non-executable file without exposing its path      |

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Missing command errors remain private
  @e2e-exempt
  Scenario: Missing command errors remain private
    Given a consumer command with a missing absolute executable
    When conformance attempts to start the command
    Then the missing-command error names only the consumer phase and safe failure category

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Invalid checkout command errors remain private
  @e2e-exempt
  Scenario: Invalid checkout command errors remain private
    Given a consumer command removes its checkout before the next command boundary
    When conformance revalidates the checkout identity after that command
    Then the invalid-checkout error names only the consumer phase and safe identity category

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / Conformance setup filesystem errors remain private
  @e2e-exempt
  Scenario Outline: Conformance setup filesystem errors remain private
    Given a conformance <surface> containing a unique private path sentinel
    When conformance attempts filesystem setup
    Then the setup error names only its safe category and never the private path

    Examples:
      | surface                 |
      | unavailable manifest   |
      | uncreatable shared root |

  # Exemption(e2e): requires deterministic timing and multiple failures across four temporary checkout processes; alternative-proof: test:integration / Independent bootstrap lanes run concurrently behind one phase barrier
  @e2e-exempt
  Scenario: Independent bootstrap lanes run concurrently behind one phase barrier
    Given four consumers with sequential local bootstrap commands and multiple failing lanes
    When the generic harness executes the bootstrap phase
    Then consumer lanes overlap failures aggregate deterministically and no later phase starts

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A consumer that waits out a capacity deferral passes its probe
  @e2e-exempt
  Scenario: A consumer that waits out a capacity deferral passes its probe
    Given a consumer whose declared probe waits for capacity to free
    When conformance saturates that consumer's probe root before running it
    Then the consumer is accepted for having retried instead of surrendering

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A consumer that reads a capacity deferral as final fails its probe
  @e2e-exempt
  Scenario: A consumer that reads a capacity deferral as final fails its probe
    Given a consumer whose declared probe treats a verified never-started exit 124 as final
    When conformance saturates that consumer's probe root before running it
    Then conformance rejects it rather than trusting any later overlap result

  # Exemption(e2e): requires an allow-capacity-skip manifest with a synthetic protocol-mismatch command; alternative-proof: test:integration / A protocol mismatch cannot pass as a capacity skip
  @e2e-exempt
  Scenario: A protocol mismatch cannot pass as a capacity skip
    Given an allow-capacity-skip consumer whose coordination check exits 125
    When conformance classifies the protocol mismatch
    Then conformance keeps the mismatch fatal and does not run later gates

  # Exemption(e2e): requires an allow-capacity-skip manifest with a synthetic capacity-deferral command and receipt; alternative-proof: test:integration / A never-started capacity deferral is skipped
  @e2e-exempt
  Scenario: A never-started capacity deferral is skipped
    Given an allow-capacity-skip coordination check that exits 124 naming hippo.limit.capacity-deferred with a new never-started receipt
    When conformance classifies the capacity deferral
    Then conformance skips that check instead of failing

  # Exemption(e2e): requires an allow-capacity-skip manifest with a synthetic pressure-shed command; alternative-proof: test:integration / A pressure shed cannot pass as a capacity skip
  @e2e-exempt
  Scenario Outline: A pressure shed cannot pass as a capacity skip
    Given an allow-capacity-skip coordination check that exits 124 naming hippo.limit.pressure-shed <receipt>
    When conformance classifies the pressure shed
    Then conformance keeps the shed fatal and does not run later gates

    Examples:
      | receipt                            |
      | without a never-started receipt    |
      | beside a new never-started receipt |

  # Exemption(e2e): a consumer manifest and its checkouts are driven by the harness, outside any one compiled binary run; alternative-proof: test:integration / A probe that never reaches admission cannot pass by returning early
  @e2e-exempt
  Scenario: A probe that never reaches admission cannot pass by returning early
    Given a consumer whose declared probe never consults HIPPO
    When conformance saturates that consumer's probe root before running it
    Then conformance rejects it for returning before capacity could free

  Scenario Outline: A signal ends a conformance run with the signal status
    Given a conformance run whose first consumer gate is still running
    When hippo-conformance receives <signal>
    Then hippo-conformance exits <status> and still reports the stopped gate

    Examples:
      | signal  | status |
      | SIGINT  | 130    |
      | SIGTERM | 143    |
