Feature: Bounded runtime evidence
  Raw evidence retains a recent window while summaries cover the complete monitored lifetime.

  # Exemption(e2e): a compiled binary run cannot age, seed, or count evidence files in its shared root; alternative-proof: test:integration / Active evidence keeps only the newest raw chunks
  @e2e-exempt
  Scenario: Active evidence keeps only the newest raw chunks
    Given a guarded evidence stream with small test chunks
    When the stream exceeds all retained raw chunks
    Then only the bounded newest raw chunks remain

  # Exemption(e2e): a compiled binary run cannot age, seed, or count evidence files in its shared root; alternative-proof: test:integration / A lifetime summary counts every recorded sample after the raw chunks rotate
  @e2e-exempt
  Scenario: A lifetime summary counts every recorded sample after the raw chunks rotate
    Given a guarded evidence stream with small test chunks
    When the stream exceeds all retained raw chunks
    Then the evidence summary counts every recorded sample

  # Exemption(e2e): a compiled binary run cannot age, seed, or count evidence files in its shared root; alternative-proof: test:integration / A shared root admits at most twenty live evidence streams
  @e2e-exempt
  Scenario: A shared root admits at most twenty live evidence streams
    Given twenty live evidence streams in one shared root
    When another evidence stream starts
    Then the new stream is rejected before raw evidence is created

  # Exemption(e2e): a compiled binary run cannot age, seed, or count evidence files in its shared root; alternative-proof: test:integration / Inactive evidence is pruned to the shared storage budget
  @e2e-exempt
  Scenario: Inactive evidence is pruned to the shared storage budget
    Given inactive evidence above the shared storage budget
    When evidence retention is enforced
    Then the oldest inactive evidence is removed below the budget

  Scenario: A refused evidence root stops a run before launch
    Given a state root HIPPO is not permitted to create
    When a guarded run is requested with that state root
    Then it exits 125 naming hippo.evidence.unwritable and no child starts

  Scenario Outline: A refused coordination write stops a run before launch
    Given a state root whose <coordination state> refuses writes
    When a guarded run is requested with that state root
    Then it exits 125 naming hippo.evidence.unwritable and no child starts

    Examples:
      | coordination state             |
      | coordination lock              |
      | reservation identity directory |
      | session directory              |

  Scenario: Status reports a coordination lock it cannot open as a refused write
    Given a reservation state root whose coordination lock refuses writes
    When status is requested with that state root
    Then status exits 125 naming hippo.evidence.unwritable

  Scenario: A refused never-started receipt is reported rather than hidden by the signal
    Given a queued run whose receipt directory refuses writes
    When the queued run receives SIGINT before it is admitted
    Then it exits 125 naming hippo.evidence.unwritable and no child starts

  # Exemption(e2e): requires injected host samples that fail, or change the command, at a deterministic point in admission sampling; alternative-proof: test:unit / A run HIPPO stops before launch is summarized as admission-failed
  @e2e-exempt
  Scenario Outline: A run HIPPO stops before launch is summarized as admission-failed
    Given a guarded run that has begun sampling the host
    When <failure> before its child starts
    Then it exits 125 naming <reason>, its child never starts, and its lifetime summary records the outcome admission-failed
    And history filtered to the outcome admission-failed lists that run

    Examples:
      | failure                                                    | reason                    |
      | its host evidence becomes unreadable                       | hippo.host.unreadable     |
      | a signal stops it and its never-started receipt is refused | hippo.evidence.unwritable |
      | its command stops being executable                         | hippo.supervision.failed  |

  # Exemption(e2e): requires host samples that fail, or a command that stops being executable, at a deterministic point in admission sampling; alternative-proof: test:unit / An admission-failed summary carries no child usage fields
  @e2e-exempt
  Scenario Outline: An admission-failed summary carries no child usage fields
    Given a guarded run that has begun sampling the host
    When <failure> before its child starts
    Then its lifetime summary carries no child usage fields

    Examples:
      | failure                                                    |
      | its host evidence becomes unreadable                       |
      | a signal stops it and its never-started receipt is refused |
      | its command stops being executable                         |

  Scenario: A passed run records the CPU and wall time its child used
    Given an empty evidence root for guarded runs
    When a guarded child keeps one CPU busy for about one second
    And JSON history is requested for thirty days
    Then the history row records at least 0.8 seconds of child CPU and at least 1 second of child wall time

  Scenario: A history row carries no command, argument, working directory, or path after a passed run
    Given an empty evidence root for guarded runs
    When a guarded child keeps one CPU busy for about one second
    And JSON history is requested for thirty days
    Then the history row carries no command, argument, working directory, or path

  Scenario: A waited grandchild counts toward the run's child CPU
    Given an empty evidence root for guarded runs
    When a guarded child waits for a grandchild that keeps one CPU busy for about one second
    And JSON history is requested for thirty days
    Then the history row records at least 0.8 seconds of child CPU

  Scenario: A failed run still records the CPU its child used
    Given an empty evidence root for guarded runs
    When a guarded child keeps one CPU busy for about one second and then exits 3
    And JSON history is requested for thirty days
    Then the history row outcome reads task-failed and records at least 0.8 seconds of child CPU

  # On Linux the launcher reaps the orphaned helper and records its CPU; elsewhere the helper is not reaped and the row records none.
  # Exemption(e2e): requires synthetic critical pressure that the compiled binary cannot inject; alternative-proof: test:integration / A shed run records the child usage of the descendants it reaped
  @e2e-exempt
  Scenario: A shed run records the child usage of the descendants it reaped
    Given an empty evidence root for guarded runs
    When a guarded child starts a CPU-busy grandchild that the guard never waits for and critical pressure sheds it
    And JSON history is requested for thirty days
    Then the history row reads pressure-shed and records the child CPU its reaped descendants used

  Scenario: Compacting a summary keeps its child usage
    Given a passed run from the previous day that recorded its child usage
    When a later guarded run completes
    And JSON history is requested for thirty days
    Then the history row still records at least 0.8 seconds of child CPU and at least 1 second of child wall time

  Scenario: A summary written before child usage was recorded still reads
    Given a passed run whose summary predates child usage fields
    When JSON history is requested for thirty days
    Then the history row reads passed and carries no child usage fields

  # Behaviour: HI-EVD-004
  # Exemption(e2e): a compiled binary run cannot age, seed, or count evidence files in its shared root; alternative-proof: test:integration / Completed prior-day evidence is compacted into daily raw and history files within their windows
  @e2e-exempt
  Scenario: Completed prior-day evidence is compacted into daily raw and history files within their windows
    Given completed prior-day evidence and aged raw and history archives in one shared root
    When evidence retention is enforced on the next day
    Then prior-day evidence is archived, today's stream is kept as written, and only archives within seven days of raw and thirty days of history remain
