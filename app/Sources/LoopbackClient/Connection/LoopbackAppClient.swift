import Foundation

/// The App's connection to `loopbackd` (SPEC §18.12): connect, verify the server uid, read
/// `ui.token`, negotiate with `hello`, subscribe on its own connection, assemble the snapshot, apply
/// deltas, and reconnect with backoff when the link drops.
///
/// Commands from the UI go through `request(_:params:as:)`. Blocking methods (§6.1: `tasks.wait`,
/// `clients.wait_approval`, and `subscribe`) never share the subscription connection.
public actor LoopbackAppClient {
    public nonisolated let model: LoopbackModel
    private var options: LoopbackConnectionOptions
    private var backoff: ReconnectBackoff

    private var runTask: Task<Void, Never>?
    private var serviceConnection: LoopbackConnection?
    private var subscriptionConnection: LoopbackConnection?
    private var stopped = true

    /// - Parameter backoff: reconnect schedule; tests shorten it (§18.12 default 0.5 s → 10 s).
    public init(
        options: LoopbackConnectionOptions,
        model: LoopbackModel,
        backoff: ReconnectBackoff = ReconnectBackoff()
    ) {
        self.options = options
        self.model = model
        self.backoff = backoff
    }

    // MARK: - Lifecycle

    /// Starts the connect/subscribe loop. Idempotent.
    public func start() {
        guard runTask == nil else { return }
        stopped = false
        runTask = Task { [weak self] in
            await self?.runLoop()
        }
    }

    /// Stops the loop and drops both connections. The model keeps the last snapshot (§11.2).
    public func stop() {
        stopped = true
        runTask?.cancel()
        runTask = nil
        serviceConnection?.close()
        serviceConnection = nil
        subscriptionConnection?.close()
        subscriptionConnection = nil
        let model = model
        Task { @MainActor in model.markDisconnected() }
    }

    /// Re-enters the loop after the user resolved a version mismatch (§6.9: "等待用户").
    public func restart() {
        stop()
        start()
    }

    /// Lets the App report that the background service is disabled in Login Items (§3.6, §15).
    public func reportServiceDisabled(_ disabled: Bool) async {
        if disabled {
            await MainActor.run { [model] in model.setConnectionState(.serviceDisabled) }
        }
    }

    // MARK: - Loop (§18.12)

    private func runLoop() async {
        await setState(.connecting)
        while !stopped && !Task.isCancelled {
            do {
                let session = try await openSession()
                backoff.reset()
                await MainActor.run { [model] in
                    model.setConnectionState(.connected)
                    model.noteServerVersion(session.serverVersion)
                    model.noteError(nil)
                }
                await pump(session)
                closeServiceConnection()
                // §18.12: the link dropped — gray the list out and go back to connecting.
                await MainActor.run { [model] in
                    model.markDisconnected()
                    model.setConnectionState(.connecting)
                }
            } catch let error as LoopbackClientError {
                closeServiceConnection()
                if error.isVersionMismatch {
                    // §18.12: show the version banner and wait for the user; do not spin.
                    await MainActor.run { [model] in
                        model.setConnectionState(.versionMismatch(serverVersion: model.serverVersion))
                        model.markDisconnected(error: error.message)
                    }
                    return
                }
                if error.isConnectMissing {
                    // AM-003: nothing listens on the configured socket; a degraded service may still
                    // be reachable through the diagnostic socket.
                    switch await diagnose() {
                    case .degraded(let report):
                        await MainActor.run { [model] in
                            model.setConnectionState(.degraded(reason: report.reason))
                            model.noteServerVersion(report.serverVersion)
                            model.markDisconnected(error: report.reason ?? "数据文件无法打开")
                        }
                        // Keep retrying the configured socket: the service may recover (§16 F8).
                    case .versionMismatch(let serverVersion):
                        await MainActor.run { [model] in
                            model.setConnectionState(.versionMismatch(serverVersion: serverVersion))
                            model.markDisconnected(error: LoopbackClientError.versionMismatch(serverVersion: serverVersion, range: nil).message)
                        }
                        return
                    case .identityMismatch(let probeError):
                        await MainActor.run { [model] in
                            model.setConnectionState(.notRunning)
                            model.markDisconnected(error: probeError.message)
                        }
                    case .unavailable:
                        await MainActor.run { [model] in
                            model.setConnectionState(.notRunning)
                            model.markDisconnected(error: LoopbackClientError.notConnected.message)
                        }
                    }
                } else {
                    await MainActor.run { [model] in
                        model.markDisconnected(error: error.message)
                        model.setConnectionState(error.isServiceNotRunning ? .notRunning : .connecting)
                    }
                }
            } catch {
                closeServiceConnection()
                await MainActor.run { [model] in
                    model.markDisconnected(error: error.localizedDescription)
                    model.setConnectionState(.connecting)
                }
            }

            if stopped || Task.isCancelled { break }
            let delay = backoff.next()
            if (try? await Task.sleep(for: delay)) == nil { break }
            if stopped || Task.isCancelled { break }
        }
    }

    private struct Session {
        var service: LoopbackConnection
        var subscription: AsyncStream<EventEnvelope>
        var serverVersion: String
    }

    /// AM-003: probe the degraded diagnostic socket when the configured socket cannot be connected.
    private enum Diagnosis {
        case degraded(DiagnosticReport)
        case versionMismatch(String?)
        case identityMismatch(LoopbackClientError)
        case unavailable
    }

    private func diagnose() async -> Diagnosis {
        do {
            let report = try await DiagnosticProbe.probe(options: options)
            return .degraded(report)
        } catch let error as LoopbackClientError {
            if error.isVersionMismatch { return .versionMismatch(nil) }
            if case .serverIdentityMismatch = error { return .identityMismatch(error) }
            return .unavailable
        } catch {
            return .unavailable
        }
    }

    /// §18.12: connect + verify + hello, then `subscribe` on a dedicated connection (§6.1).
    private func openSession() async throws -> Session {
        let options = self.options
        let service = try await LoopbackConnection.connect(options: options)
        let (stream, continuation) = AsyncStream<EventEnvelope>.makeStream()
        let subscription: LoopbackConnection
        do {
            subscription = try await LoopbackConnection.connect(
                options: options,
                onEvent: { envelope in continuation.yield(envelope) },
                onClose: { _ in continuation.finish() }
            )
        } catch {
            continuation.finish()
            service.close()
            throw error
        }
        do {
            _ = try await subscription.channel.call(
                .subscribe,
                params: EmptyParams(),
                token: subscription.token,
                as: SubscribeResult.self
            )
        } catch {
            continuation.finish()
            subscription.close()
            service.close()
            throw Self.mapError(error)
        }
        serviceConnection = service
        subscriptionConnection = subscription
        return Session(service: service, subscription: stream, serverVersion: service.helloResult.serverVersion)
    }

    private func pump(_ session: Session) async {
        defer { closeSubscriptionConnection() }
        var accumulator = SnapshotAccumulator()
        for await envelope in session.subscription {
            switch accumulator.feed(envelope) {
            case .delta(let delta):
                await applyDelta(delta)
            case .snapshot(let snapshot, let pending):
                // Replace the whole model in one step (§6.6, §18.12).
                await MainActor.run { [model] in model.replace(with: snapshot) }
                for delta in pending {
                    await applyDelta(delta)
                }
            case .snapshotPart:
                break
            case .inconsistent(let reason):
                await MainActor.run { [model] in model.noteError(reason) }
            }
        }
    }

    private func applyDelta(_ envelope: EventEnvelope) async {
        let payload = envelope.payload
        let seq = envelope.seq
        await MainActor.run { [model] in
            _ = model.apply(event: payload, seq: seq)
        }
    }

    private func closeServiceConnection() {
        serviceConnection?.close()
        serviceConnection = nil
    }

    private func closeSubscriptionConnection() {
        subscriptionConnection?.close()
        subscriptionConnection = nil
    }

    private func setState(_ state: ConnectionState) async {
        await MainActor.run { [model] in model.setConnectionState(state) }
    }

    // MARK: - Commands

    /// Sends one RPC. Blocking methods get their own connection (§6.1). On `UNAUTHENTICATED` the
    /// client re-reads `ui.token` and retries exactly once (§16 F17).
    public func request<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName,
        params: P?,
        as resultType: R.Type,
        dedicated: Bool = false
    ) async throws -> R {
        let useDedicated = dedicated || method.isBlocking
        if useDedicated {
            let connection = try await connectOrThrow()
            defer { connection.close() }
            return try await call(method, params: params, on: connection)
        }
        let connection = try await serviceConnectionForRequests()
        do {
            return try await call(method, params: params, on: connection)
        } catch let error as ProtocolError where error.code == .unauthenticated {
            // §16 F17: the token file may have been regenerated; re-read it and retry once.
            connection.close()
            serviceConnection = nil
            let fresh = try await serviceConnectionForRequests()
            return try await call(method, params: params, on: fresh)
        }
    }

    /// `notify.ack` after the App has shown the notifications (§6.5.4, §12.4).
    public func acknowledge(ids: [String]) async throws {
        guard !ids.isEmpty else { return }
        _ = try await request(.notifyAck, params: NotifyAckParams(ids: ids), as: EmptyParams.self)
    }

    private func call<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName,
        params: P?,
        on connection: LoopbackConnection
    ) async throws -> R {
        do {
            return try await connection.channel.call(method, params: params, token: connection.token, as: R.self)
        } catch let error as RPCChannelError {
            throw LoopbackClientError.channel(error)
        } catch let error as SocketTransportError {
            throw LoopbackClientError.transport(error)
        }
    }

    private func serviceConnectionForRequests() async throws -> LoopbackConnection {
        if let existing = serviceConnection, !existing.channel.transport.isClosed {
            return existing
        }
        let connection = try await connectOrThrow()
        serviceConnection = connection
        return connection
    }

    private func connectOrThrow() async throws -> LoopbackConnection {
        do {
            return try await LoopbackConnection.connect(options: options)
        } catch let error as LoopbackClientError {
            throw error
        } catch {
            throw Self.mapError(error)
        }
    }

    private static func mapError(_ error: any Error) -> LoopbackClientError {
        if let error = error as? LoopbackClientError { return error }
        if let error = error as? ProtocolError {
            if error.code == .unsupportedVersion {
                return .versionMismatch(serverVersion: nil, range: nil)
            }
            return .protocolError(error)
        }
        if let error = error as? RPCChannelError { return .channel(error) }
        if let error = error as? SocketTransportError { return .transport(error) }
        if let error = error as? LoopbackPathError { return .path(error) }
        return .channel(.connectionClosed)
    }

    /// Re-reads `ui.token` before the next connect: `LoopbackConnection.connect` always reads the
    /// file, so a regenerated token is picked up without extra state (§16 F17).
    public func updateOptions(_ options: LoopbackConnectionOptions) {
        self.options = options
    }
}
