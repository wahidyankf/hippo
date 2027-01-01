# Runtime

Runtime effects preserve coordination locks, liveness identities, launcher handshakes, process-group retirement, and
terminal ownership as one coherent boundary. On Linux that retirement also covers the launcher's descendants.
Application use cases own admission retries and supervision order.
