import Foundation

/// Wire-level failures of an NDJSON connection (SPEC §6.1, §6.2).
public enum RPCChannelError: Error, Equatable, Sendable {
    case connectionClosed
    /// A line exceeded `rpc.max_line_bytes`; the connection is dropped (§6.1).
    case lineTooLong(limit: Int)
    case malformedLine(String)
    case requestTooLarge(bytes: Int, limit: Int)
    case timedOut
    case cancelled
}

/// One NDJSON connection (SPEC §6.1): requests go out with a client id, responses come back matched by
/// that id, and event envelopes are handed to the subscriber. A connection is used by one logical
/// client at a time; `tasks.wait`, `clients.wait_approval` and `subscribe` hold it for their lifetime,
/// so callers open another connection for those (§6.1).
public final class RPCChannel: @unchecked Sendable {
    public let transport: SocketTransport
    public let maxLineBytes: Int

    private let stateLock = NSLock()
    private let writeQueue = DispatchQueue(label: "dev.loopback.rpc.write")
    private var pending: [String: (Result<Data, any Error>) -> Void] = [:]
    private var nextID = 0
    private var closingError: (any Error)?
    private var eventHandler: (@Sendable (EventEnvelope) -> Void)?
    private var closeHandler: (@Sendable ((any Error)?) -> Void)?

    private let reader: LineReader
    private let readQueue = DispatchQueue(label: "dev.loopback.rpc.read")
    private var started = false

    /// - Parameter maxLineBytes: `rpc.max_line_bytes`, default 1 MiB (§14.1).
    public init(transport: SocketTransport, maxLineBytes: Int = 1_048_576) {
        self.transport = transport
        self.maxLineBytes = maxLineBytes
        self.reader = LineReader(transport: transport, maxLineBytes: maxLineBytes)
    }

    deinit {
        transport.shutdown()
        transport.closeFileDescriptor()
    }

    /// Starts the read loop. `onEvent` runs on the reader thread; `onClose` runs once when the
    /// connection ends, with the error that ended it (nil for a clean close).
    public func start(
        onEvent: @escaping @Sendable (EventEnvelope) -> Void,
        onClose: (@Sendable ((any Error)?) -> Void)? = nil
    ) {
        stateLock.lock()
        defer { stateLock.unlock() }
        guard !started else { return }
        started = true
        eventHandler = onEvent
        closeHandler = onClose
        readQueue.async { [self] in runReadLoop() }
    }

    /// Sends one request and waits for the response with the same id. Throws `ProtocolError` for a
    /// failed response; the caller branches on `code`, never on `message` (§6.2).
    public func call<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName,
        params: P?,
        token: String?,
        as resultType: R.Type,
        timeout: Duration? = nil
    ) async throws -> R {
        let id = makeRequestID()
        let envelope = RequestEnvelope<P>(id: id, method: method, token: token, params: params)
        let payload: Data
        do {
            payload = try JSONEncoder().encode(envelope)
        } catch {
            throw error
        }
        guard payload.count <= maxLineBytes else {
            throw RPCChannelError.requestTooLarge(bytes: payload.count, limit: maxLineBytes)
        }
        var line = payload
        line.append(0x0A)

        let frame = line
        let waitSeconds: Int
        switch method {
        case .tasksWait: waitSeconds = (params as? TasksWaitParams)?.timeoutS ?? 300
        case .clientsWaitApproval: waitSeconds = (params as? ClientsWaitApprovalParams)?.timeoutS ?? 300
        case .tasksClaim: waitSeconds = (params as? TasksClaimParams)?.waitS ?? 0
        default: waitSeconds = 0
        }
        let deadline = timeout ?? .seconds(min(max(waitSeconds, 0), 300) + 30)
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                stateLock.lock()
                let timer = Task<Void, Never> {
                    do { try await Task.sleep(for: deadline) } catch { return }
                    finish(id: id, result: .failure(RPCChannelError.timedOut))
                }
                let decode: (Result<Data, any Error>) -> Void = { result in
                    timer.cancel()
                    switch result {
                    case .failure(let error):
                        continuation.resume(throwing: error)
                    case .success(let data):
                        do {
                            let response = try LoopbackDecoder.make().decode(ResponseEnvelope<R>.self, from: data)
                            continuation.resume(returning: try response.get())
                        } catch {
                            continuation.resume(throwing: error)
                        }
                    }
                }
                if Task.isCancelled || closingError != nil {
                    let error = closingError ?? RPCChannelError.cancelled
                    timer.cancel()
                    stateLock.unlock()
                    continuation.resume(throwing: error)
                    return
                }
                pending[id] = decode
                stateLock.unlock()

                writeQueue.async { [self] in
                    stateLock.lock()
                    let active = pending[id] != nil
                    stateLock.unlock()
                    guard active else { return }
                    do { try transport.write(frame) }
                    catch { transport.shutdown() }
                }
            }
        } onCancel: {
            finish(id: id, result: .failure(RPCChannelError.cancelled))
        }
    }

    /// Closes the connection; pending calls fail with `connectionClosed`.
    public func close() {
        transport.shutdown()
    }

    /// Removes a pending call and resumes it exactly once. Safe from any thread.
    private func finish(id: String, result: Result<Data, any Error>) {
        stateLock.lock()
        let resume = pending.removeValue(forKey: id)
        stateLock.unlock()
        resume?(result)
    }

    private func makeRequestID() -> String {
        stateLock.lock()
        defer { stateLock.unlock() }
        nextID += 1
        return "c-\(nextID)"
    }

    private func runReadLoop() {
        var closeError: (any Error)?
        while true {
            do {
                guard let line = try reader.readLine() else {
                    closeError = nil
                    break
                }
                try handleLine(line)
            } catch let error as LineReader.LineTooLong {
                closeError = RPCChannelError.lineTooLong(limit: error.limit)
                break
            } catch let error as RPCChannelError {
                closeError = error
                break
            } catch {
                closeError = error
                break
            }
        }
        transport.shutdown()
        transport.closeFileDescriptor()
        stateLock.lock()
        closingError = closeError ?? RPCChannelError.connectionClosed
        let waiters = pending
        pending.removeAll()
        let onClose = closeHandler
        closeHandler = nil
        stateLock.unlock()
        for (_, resume) in waiters {
            resume(.failure(closingError ?? RPCChannelError.connectionClosed))
        }
        onClose?(closeError)
    }

    private func handleLine(_ line: Data) throws {
        let header: EnvelopeHeader
        do {
            header = try LoopbackDecoder.make().decode(EnvelopeHeader.self, from: line)
        } catch {
            throw RPCChannelError.malformedLine(String(decoding: line.prefix(200), as: UTF8.self))
        }
        guard header.v == protocolVersion else {
            throw RPCChannelError.malformedLine("unsupported envelope version \(header.v)")
        }
        if header.event != nil {
            let envelope: EventEnvelope
            do {
                envelope = try LoopbackDecoder.make().decode(EventEnvelope.self, from: line)
            } catch {
                throw RPCChannelError.malformedLine(String(decoding: line.prefix(200), as: UTF8.self))
            }
            stateLock.lock()
            let handler = eventHandler
            stateLock.unlock()
            handler?(envelope)
            return
        }
        guard let id = header.id else {
            throw RPCChannelError.malformedLine("response without id")
        }
        finish(id: id, result: .success(line))
    }
}
