import Foundation

@testable import LoopbackClient

/// A scripted NDJSON Unix-socket server for the client tests (SPEC §6.1). Tests provide a script that
/// answers each request; the server records every request it saw so tests can assert protocol use
/// (for example that the AM-003 diagnostic socket only received `hello` and `status`).
final class FakeServer: @unchecked Sendable {
    struct Request: Sendable, Equatable {
        var connection: Int
        var v: Int
        var id: String
        var method: String
        var token: String?
        var params: JSONValue?
    }

    struct Reply: Sendable {
        var frames: [Data]
        var close: Bool
        init(frames: [Data] = [], close: Bool = false) {
            self.frames = frames
            self.close = close
        }
    }

    let directory: String
    let socketPath: String

    private let listenFD: Int32
    private let lock = NSLock()
    private let writeLock = NSLock()
    private var clients: [Int: SocketTransport] = [:]
    private var log: [Request] = []
    private var connections = 0
    private var acceptRunning = true
    private var started = false
    private var listenerClosed = false

    /// Set before `start()`. Called on a background thread.
    var script: @Sendable (Request) -> Reply = { _ in Reply() }

    init(directory: String) throws {
        self.directory = directory
        self.socketPath = directory + "/s.sock"
        try FileManager.default.createDirectory(
            atPath: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw SocketTransportError.createFailed(errno: errno) }

        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        let bytes = Array(socketPath.utf8)
        let capacity = MemoryLayout.size(ofValue: address.sun_path)
        withUnsafeMutablePointer(to: &address.sun_path) { pointer in
            pointer.withMemoryRebound(to: CChar.self, capacity: capacity) { destination in
                for (index, byte) in bytes.enumerated() { destination[index] = CChar(bitPattern: byte) }
                destination[bytes.count] = 0
            }
        }
        var mutable = address
        let bound = withUnsafePointer(to: &mutable) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockaddrPointer in
                Darwin.bind(fd, sockaddrPointer, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard bound == 0 else {
            let code = errno
            close(fd)
            throw SocketTransportError.connectFailed(path: socketPath, errno: code)
        }
        guard listen(fd, 16) == 0 else {
            let code = errno
            close(fd)
            throw SocketTransportError.connectFailed(path: socketPath, errno: code)
        }
        self.listenFD = fd
    }

    deinit {
        stop()
        try? FileManager.default.removeItem(atPath: directory)
    }

    func start() {
        lock.lock()
        guard acceptRunning, !started else { lock.unlock(); return }
        started = true
        lock.unlock()
        let thread = Thread { self.acceptLoop() }
        thread.start()
    }

    func stop() {
        lock.lock()
        guard acceptRunning else { lock.unlock(); return }
        acceptRunning = false
        let transports = clients
        clients.removeAll()
        if !listenerClosed { Darwin.shutdown(listenFD, SHUT_RDWR) }
        if !started { close(listenFD); listenerClosed = true }
        lock.unlock()
        for (_, transport) in transports { transport.shutdown() }
    }

    var requests: [Request] {
        lock.lock()
        defer { lock.unlock() }
        return log
    }

    func requests(method: String) -> [Request] {
        requests.filter { $0.method == method }
    }

    var connectionCount: Int {
        lock.lock()
        defer { lock.unlock() }
        return connections
    }

    /// Waits until `count` requests have been seen (or the timeout expires).
    @discardableResult
    func waitForRequests(_ count: Int, timeout: TimeInterval = 5) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if requests.count >= count { return true }
            Thread.sleep(forTimeInterval: 0.01)
        }
        return requests.count >= count
    }

    /// Waits until the predicate holds against the recorded requests.
    @discardableResult
    func wait(timeout: TimeInterval = 5, until predicate: ([Request]) -> Bool) -> Bool {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if predicate(requests) { return true }
            Thread.sleep(forTimeInterval: 0.01)
        }
        return predicate(requests)
    }

    func send(_ frame: Data, to connection: Int) -> Bool {
        lock.lock()
        let transport = clients[connection]
        lock.unlock()
        guard let transport else { return false }
        writeLock.lock()
        defer { writeLock.unlock() }
        do {
            try transport.write(frame + Data([0x0A]))
            return true
        } catch {
            return false
        }
    }

    func closeConnection(_ connection: Int) {
        lock.lock()
        let transport = clients.removeValue(forKey: connection)
        lock.unlock()
        transport?.shutdown()
    }

    // MARK: - Internals

    private func acceptLoop() {
        defer {
            lock.withLock {
                close(listenFD)
                listenerClosed = true
            }
        }
        while lock.withLock({ acceptRunning }) {
            let fd = accept(listenFD, nil, nil)
            if fd < 0 {
                if errno == EINTR { continue }
                return
            }
            guard let transport = try? SocketTransport(fileDescriptor: fd) else {
                continue
            }
            lock.lock()
            guard acceptRunning else {
                lock.unlock()
                transport.shutdown()
                return
            }
            connections += 1
            let index = connections
            clients[index] = transport
            lock.unlock()
            let thread = Thread { [weak self] in self?.serve(connection: index, transport: transport) }
            thread.start()
        }
    }

    private func serve(connection: Int, transport: SocketTransport) {
        let reader = LineReader(transport: transport, maxLineBytes: 16 * 1024 * 1024)
        while true {
            let line: Data
            do {
                guard let next = try reader.readLine() else { break }
                line = next
            } catch {
                break
            }
            guard let request = Self.decode(line, connection: connection) else { break }
            lock.lock()
            log.append(request)
            lock.unlock()
            let reply = script(request)
            for frame in reply.frames {
                _ = send(frame, to: connection)
            }
            if reply.close { break }
        }
        lock.lock()
        clients.removeValue(forKey: connection)
        lock.unlock()
        transport.shutdown()
        transport.closeFileDescriptor()
    }

    private static func decode(_ line: Data, connection: Int) -> Request? {
        struct Wire: Decodable {
            var v: Int
            var id: String
            var method: String
            var token: String?
            var params: JSONValue?
        }
        guard let wire = try? JSONDecoder().decode(Wire.self, from: line) else { return nil }
        return Request(connection: connection, v: wire.v, id: wire.id, method: wire.method, token: wire.token, params: wire.params)
    }
}

/// Builds the NDJSON frames a test server writes back (SPEC §6.2, §6.6).
enum Wire {
    static func success<R: Codable & Sendable & Equatable>(id: String, _ result: R) -> Data {
        var data = try! JSONEncoder().encode(ResponseEnvelope(id: id, ok: true, result: result))
        // Keep the frame as one line even if the encoder emitted pretty output.
        data = data.filter { $0 != 0x0A }
        return data
    }

    static func failure(id: String, code: ErrorCode, message: String = "错误") -> Data {
        let error = ProtocolError(code: code, message: message)
        var data = try! JSONEncoder().encode(ResponseEnvelope<EmptyParams>(id: id, ok: false, error: error))
        data = data.filter { $0 != 0x0A }
        return data
    }

    static func event(_ payload: EventPayload, seq: Int) -> Data {
        var data = try! JSONEncoder().encode(EventEnvelope(seq: seq, payload: payload))
        data = data.filter { $0 != 0x0A }
        return data
    }

    static func hello(
        id: String,
        version: String = "0.1.0",
        min: Int = 1,
        max: Int = 1,
        accepting: Bool = true,
        mode: ServiceMode = .normal,
        instanceID: String? = "inst_test",
        features: [String]? = nil
    ) -> Data {
        var json = [
            "\"server_version\":\"\(version)\"",
            "\"protocol\":{\"min\":\(min),\"max\":\(max)}",
            "\"service\":{\"accepting\":\(accepting),\"mode\":\"\(mode.rawValue)\"}",
            "\"instance_id\":" + (instanceID.map { "\"\($0)\"" } ?? "null"),
        ]
        if let features {
            json.append("\"features\":[" + features.map { "\"\($0)\"" }.joined(separator: ",") + "]")
        }
        let body = json.joined(separator: ",")
        return Data("{\"v\":1,\"id\":\"\(id)\",\"ok\":true,\"result\":{\(body)}}".utf8)
    }

    static func helloResult(
        version: String = "0.1.0",
        min: Int = 1,
        max: Int = 1,
        accepting: Bool = true,
        mode: ServiceMode = .normal,
        instanceID: String = "inst_test",
        features: [String]? = nil
    ) -> HelloResult {
        HelloResult(
            serverVersion: version,
            protocolRange: ProtocolRange(min: min, max: max),
            service: HelloService(accepting: accepting, mode: mode),
            instanceID: instanceID,
            features: features
        )
    }

    static func status(id: String, mode: ServiceMode = .degraded, reason: String? = "数据文件无法打开") -> Data {
        let reasonJSON = reason.map { "\"\($0)\"" } ?? "null"
        let json = "\"healthy\":false,\"mode\":\"\(mode.rawValue)\",\"degraded_reason\":\(reasonJSON)," +
            "\"server_version\":\"0.1.0\",\"uptime_s\":12"
        return Data("{\"v\":1,\"id\":\"\(id)\",\"ok\":true,\"result\":{\(json)}}".utf8)
    }

    static func subscribeOK(id: String) -> Data {
        Data("{\"v\":1,\"id\":\"\(id)\",\"ok\":true,\"result\":{}}".utf8)
    }

    /// An overlong single line (no newline inside) for the §6.1 line-limit test.
    static func oversizedLine(bytes: Int) -> Data {
        let padding = String(repeating: "x", count: bytes)
        return Data("{\"v\":1,\"id\":\"big\",\"ok\":true,\"result\":{\"padding\":\"\(padding)\"}}".utf8)
    }
}
