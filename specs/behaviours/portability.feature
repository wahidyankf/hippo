Feature: Portable host evidence
  Host-specific signals are normalized without requiring unavailable capabilities.

  # Platform(e2e): darwin; the scenario's host is a macOS one, which only the macOS collector reports; alternative-proof: test:unit / A macOS host has no swap allowance
  @e2e-on-darwin
  Scenario: A macOS host has no swap allowance
    Given a macOS host
    And that host has 8 GiB of swap of which 1 GiB is in use
    And swap counting is on
    When development pressure is assessed
    Then the swap allowance is 0 bytes

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / Linux cgroup memory limits host capacity
  @e2e-on-linux
  Scenario: Linux cgroup memory limits host capacity
    Given Linux host and cgroup memory evidence
    When the Linux evidence is collected
    Then effective memory is 4 GiB

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / Linux reclaimable file cache stays available
  @e2e-on-linux
  Scenario: Linux reclaimable file cache stays available
    Given a Linux cgroup whose usage is mostly inactive file cache
    When the Linux evidence is collected
    Then available memory excludes the inactive file cache

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / Linux without swap remains usable
  @e2e-on-linux
  Scenario: Linux without swap remains usable
    Given Linux reports no usable swap
    When development pressure is assessed
    Then swap is unavailable without causing critical pressure

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / Linux PSI detects active memory contention
  @e2e-on-linux
  Scenario: Linux PSI detects active memory contention
    Given Linux memory PSI some average is 10 percent
    When development pressure is assessed
    Then the state is warning because of memory PSI

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / Linux swap counts toward the allowance when counting is on
  @e2e-on-linux
  Scenario: Linux swap counts toward the allowance when counting is on
    Given a Linux host with 7618 MiB of memory and 1 GiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    And swap counting is on
    When development pressure is assessed
    Then the swap allowance is 8 GiB
    And the swap headroom is 7 GiB

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / The swap allowance is the smaller of memory and swap, rounded up to whole GiB
  @e2e-on-linux
  Scenario Outline: The swap allowance is the smaller of memory and swap, rounded up to whole GiB
    Given a Linux host with <memory> of memory and 1 GiB of available memory
    And that host has <swap> of swap
    And swap counting is on
    When development pressure is assessed
    Then the swap allowance is <allowance>

    Examples:
      | memory   | swap  | allowance |
      | 7618 MiB | 2 GiB | 2 GiB     |
      | 7618 MiB | 8 GiB | 8 GiB     |
      | 4 GiB    | 8 GiB | 4 GiB     |

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / A host that cannot count swap has no swap allowance
  @e2e-on-linux
  Scenario Outline: A host that cannot count swap has no swap allowance
    Given a <host> with 4 GiB of memory and 1 GiB of available memory
    And that host has <swap>
    And swap counting is on
    When development pressure is assessed
    Then the swap allowance is 0 bytes

    Examples:
      | host       | swap                    |
      | Linux host | no swap                 |
      | Linux host | swap that is unreadable |

  # Platform(e2e): linux; the swap allowance, memory PSI, and cgroup limits are Linux kernel evidence, which the macOS collector does not read; alternative-proof: test:unit / Swap is not counted when the setting is off
  @e2e-on-linux
  Scenario: Swap is not counted when the setting is off
    Given a Linux host with 4 GiB of memory and 1 GiB of available memory
    And that host has 8 GiB of swap of which 1 GiB is in use
    When development pressure is assessed
    Then the swap allowance is absent
