import Foundation
import Testing

@testable import LoopbackClient

// Connection-level tests: the client-side uid check (P-09), hello negotiation (P-15), the NDJSON line
// limit (P-01), reconnect backoff (§18.12), and the AM-003 degraded diagnostic socket.

private func helloParams() -> HelloParams {
    HelloParams(client: HelloClient(kind: "app", version: "0.1.0"))
}

@Suite("P-09 / P-15 连接与握手")
struct ConnectionTests {
    @Test("P-09: 服务端 uid 不符时客户端断开并报「回环服务身份异常」")
    func rejectsForeignServerUID() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }
        server.script = { request in .init(frames: [Wire.hello(id: request.id)]) }
        server.start()

        let ownUID = geteuid()
        let options = LoopbackConnectionOptions(
            paths: sandbox.paths(socketPath: server.socketPath),
            clientVersion: "0.1.0",
            expectedServerUID: ownUID &+ 1
        )

        var caught: LoopbackClientError?
        do {
            _ = try await LoopbackConnection.connect(options: options)
            Issue.record("期望 uid 校验失败")
        } catch let error as LoopbackClientError {
            caught = error
        }
        #expect(caught == .serverIdentityMismatch(serverUID: ownUID, expectedUID: ownUID &+ 1))
        #expect(caught?.message.contains("回环服务身份异常") == true)
        // The client never sent a hello to a server it does not trust.
        #expect(server.requests(method: "hello").isEmpty)
    }

    @Test("P-09: 默认以自身 uid 校验，同 uid 的假服务可连接")
    func acceptsOwnUID() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }
        server.script = { request in .init(frames: [Wire.hello(id: request.id)]) }
        server.start()

        let options = LoopbackConnectionOptions(paths: sandbox.paths(socketPath: server.socketPath), clientVersion: "0.1.0")
        let connection = try await LoopbackConnection.connect(options: options)
        defer { connection.close() }
        #expect(connection.helloResult.serverVersion == "0.1.0")
        #expect(connection.isCompatible)
        #expect(connection.token == "ui-token-test")
        #expect(server.requests(method: "hello").first?.token == "ui-token-test")
    }

    @Test("P-15: hello 协议范围不兼容时得到版本不匹配")
    func helloRangeMismatch() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }
        server.script = { request in .init(frames: [Wire.hello(id: request.id, min: 2, max: 2)]) }
        server.start()

        let options = LoopbackConnectionOptions(paths: sandbox.paths(socketPath: server.socketPath), clientVersion: "0.1.0")
        do {
            _ = try await LoopbackConnection.connect(options: options)
            Issue.record("期望版本不匹配")
        } catch let error as LoopbackClientError {
            #expect(error.isVersionMismatch)
            #expect(error.message.contains("版本不匹配"))
        }
    }

    @Test("P-15: hello 返回 UNSUPPORTED_VERSION 时按版本不匹配处理")
    func helloUnsupportedVersionError() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }
        server.script = { request in .init(frames: [Wire.failure(id: request.id, code: .unsupportedVersion, message: "unrelated wording")]) }
        server.start()

        let options = LoopbackConnectionOptions(paths: sandbox.paths(socketPath: server.socketPath), clientVersion: "0.1.0")
        do {
            _ = try await LoopbackConnection.connect(options: options)
            Issue.record("期望版本不匹配")
        } catch let error as LoopbackClientError {
            #expect(error.isVersionMismatch)
        }
    }

    @Test("P-01: 超过单行上限的响应会断开连接")
    func lineLimitClosesConnection() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }
        server.script = { _ in .init(frames: [Wire.oversizedLine(bytes: 1_048_577)]) }
        server.start()

        let transport = try SocketTransport.connect(path: server.socketPath)
        let channel = RPCChannel(transport: transport)
        channel.start(onEvent: { _ in })
        do {
            _ = try await channel.call(.hello, params: helloParams(), token: nil, as: HelloResult.self)
            Issue.record("期望 lineTooLong")
        } catch let error as RPCChannelError {
            #expect(error == .lineTooLong(limit: 1_048_576))
        }
    }

    @Test("§18.12: 重连退避从 0.5 秒翻倍到 10 秒")
    func backoffSchedule() {
        var backoff = ReconnectBackoff()
        var delays: [Double] = []
        for _ in 0..<8 { delays.append(seconds(backoff.next())) }
        #expect(delays == [0.5, 1, 2, 4, 8, 10, 10, 10])

        backoff.reset()
        #expect(seconds(backoff.next()) == 0.5)
    }

    private func seconds(_ duration: Duration) -> Double {
        let components = duration.components
        return Double(components.seconds) + Double(components.attoseconds) / 1e18
    }
}

@Suite("AM-003 降级诊断 socket")
struct DiagnosticSocketTests {
    @Test("AM-003: 正常 socket 连不上时改用诊断 socket，连接状态为降级并带原因")
    @MainActor
    func fallsBackToDiagnosticSocket() async throws {
        let sandbox = try TestSandbox()
        let diagnostic = try FakeServer(directory: sandbox.directory + "/diag")
        defer { diagnostic.stop(); sandbox.cleanup() }
        diagnostic.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id, mode: .degraded, instanceID: nil)])
            case "status":
                return .init(frames: [Wire.status(id: request.id, mode: .degraded, reason: "数据文件无法打开")])
            default:
                return .init()
            }
        }
        diagnostic.start()

        let model = LoopbackModel()
        let options = LoopbackConnectionOptions(
            paths: sandbox.paths(socketPath: sandbox.directory + "/missing/s.sock", diagnosticSocketPath: diagnostic.socketPath),
            clientVersion: "0.1.0"
        )
        let client = LoopbackAppClient(
            options: options,
            model: model,
            backoff: ReconnectBackoff(initial: .milliseconds(20), maximum: .milliseconds(100))
        )
        await client.start()
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.connection == .degraded(reason: "数据文件无法打开") })
        #expect(model.connection.bannerText == "数据文件无法打开")
        #expect(model.isStale)

        // AM-003: only hello and status; never subscribe or any other method.
        #expect(await waitUntil { diagnostic.requests(method: "status").count >= 1 })
        let methods = Set(diagnostic.requests.map(\.method))
        #expect(methods == ["hello", "status"])
        #expect(diagnostic.requests.allSatisfy { $0.token == nil })
    }

    @Test("AM-003: 诊断 socket 也连不上时按未运行处理")
    @MainActor
    func diagnosticUnavailableMeansNotRunning() async throws {
        let sandbox = try TestSandbox()
        defer { sandbox.cleanup() }

        let model = LoopbackModel()
        let options = LoopbackConnectionOptions(
            paths: sandbox.paths(
                socketPath: sandbox.directory + "/missing/s.sock",
                diagnosticSocketPath: sandbox.directory + "/missing-diag/d.sock"
            ),
            clientVersion: "0.1.0"
        )
        let client = LoopbackAppClient(
            options: options,
            model: model,
            backoff: ReconnectBackoff(initial: .milliseconds(20), maximum: .milliseconds(60))
        )
        await client.start()
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.connection == .notRunning })
        #expect(model.connection.bannerText == "本地任务服务未运行")
        #expect(model.isStale)
    }

    @Test("AM-003: 诊断 socket 同样校验服务端 uid")
    @MainActor
    func diagnosticChecksPeerUID() async throws {
        let sandbox = try TestSandbox()
        let diagnostic = try FakeServer(directory: sandbox.directory + "/diag")
        defer { diagnostic.stop(); sandbox.cleanup() }
        diagnostic.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id, mode: .degraded, instanceID: nil)])
            default:
                return .init()
            }
        }
        diagnostic.start()

        let model = LoopbackModel()
        let options = LoopbackConnectionOptions(
            paths: sandbox.paths(socketPath: sandbox.directory + "/missing/s.sock", diagnosticSocketPath: diagnostic.socketPath),
            clientVersion: "0.1.0",
            expectedServerUID: geteuid() &+ 1
        )
        let client = LoopbackAppClient(
            options: options,
            model: model,
            backoff: ReconnectBackoff(initial: .milliseconds(20), maximum: .milliseconds(60))
        )
        await client.start()
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.lastErrorMessage?.contains("回环服务身份异常") == true })
        #expect(model.connection == .notRunning)
        // Nothing was sent to a server whose uid we cannot verify.
        #expect(diagnostic.requests.isEmpty)
    }

    @Test("AM-003: 诊断 socket 返回的协议不兼容时按版本不匹配处理")
    @MainActor
    func diagnosticVersionMismatch() async throws {
        let sandbox = try TestSandbox()
        let diagnostic = try FakeServer(directory: sandbox.directory + "/diag")
        defer { diagnostic.stop(); sandbox.cleanup() }
        diagnostic.script = { request in .init(frames: [Wire.hello(id: request.id, min: 2, max: 2, instanceID: nil)]) }
        diagnostic.start()

        let model = LoopbackModel()
        let options = LoopbackConnectionOptions(
            paths: sandbox.paths(socketPath: sandbox.directory + "/missing/s.sock", diagnosticSocketPath: diagnostic.socketPath),
            clientVersion: "0.1.0"
        )
        let client = LoopbackAppClient(
            options: options,
            model: model,
            backoff: ReconnectBackoff(initial: .milliseconds(20), maximum: .milliseconds(60))
        )
        await client.start()
        defer { Task { await client.stop() } }

        #expect(await waitUntil {
            if case .versionMismatch = model.connection { return true }
            return false
        })
        #expect(diagnostic.requests(method: "status").isEmpty)
    }
}

@Test("RPC cancellation and deadline release the pending call without closing its siblings")
@MainActor
func cancelledAndExpiredCalls() async throws {
    let sandbox = try TestSandbox()
    let server = try FakeServer(directory: sandbox.directory + "/sock")
    defer { server.stop(); sandbox.cleanup() }
    server.script = { request in
        request.method == "hello" ? .init(frames: [Wire.hello(id: request.id)]) : .init()
    }
    server.start()
    let channel = RPCChannel(transport: try SocketTransport.connect(path: server.socketPath))
    channel.start(onEvent: { _ in })
    defer { channel.close() }
    let pending = Task { try await channel.call(.status, params: EmptyParams(), token: nil, as: StatusResult.self) }
    try #require(await waitUntil { !server.requests(method: "status").isEmpty })
    pending.cancel()
    await #expect(throws: RPCChannelError.cancelled) { try await pending.value }
    await #expect(throws: RPCChannelError.timedOut) {
        try await channel.call(.status, params: EmptyParams(), token: nil, as: StatusResult.self, timeout: .milliseconds(20))
    }
    let hello = try await channel.call(.hello, params: helloParams(), token: nil, as: HelloResult.self)
    #expect(hello.serverVersion == "0.1.0")
}

@Test("§6.2 并发请求按响应 id 匹配")
@MainActor
func responseIDs() async throws {
    let sandbox = try TestSandbox()
    let server = try FakeServer(directory: sandbox.directory + "/sock")
    defer { server.stop(); sandbox.cleanup() }
    server.start()
    let channel = RPCChannel(transport: try SocketTransport.connect(path: server.socketPath))
    channel.start(onEvent: { _ in })
    defer { channel.close() }
    let first = Task { try await channel.call(.status, params: EmptyParams(), token: nil, as: String.self) }
    try #require(await waitUntil { server.requests.count == 1 })
    let second = Task { try await channel.call(.status, params: EmptyParams(), token: nil, as: String.self) }
    try #require(await waitUntil { server.requests.count == 2 })
    for request in server.requests.reversed() {
        try #require(server.send(Wire.success(id: request.id, request.id), to: request.connection))
    }
    #expect(try await first.value == server.requests[0].id)
    #expect(try await second.value == server.requests[1].id)
}

@Test("正常路径上的降级服务在缺少 token 时仍可给出原因")
@MainActor
func degradedNormalSocketWithoutToken() async throws {
    let sandbox = try TestSandbox()
    let server = try FakeServer(directory: sandbox.directory + "/sock")
    defer { server.stop(); sandbox.cleanup() }
    server.script = { request in
        request.method == "hello" ? .init(frames: [Wire.hello(id: request.id, mode: .degraded, instanceID: nil)])
            : .init(frames: [Wire.status(id: request.id, mode: .degraded, reason: "数据库打开失败")])
    }
    server.start()
    let paths = sandbox.paths(socketPath: server.socketPath)
    try FileManager.default.removeItem(atPath: paths.uiTokenPath)
    let model = LoopbackModel()
    let client = LoopbackAppClient(options: .init(paths: paths, clientVersion: "1"), model: model)
    await client.start()
    #expect(await waitUntil { model.connection == .degraded(reason: "数据库打开失败") })
    await client.stop()
    #expect(server.requests.map(\.method) == ["hello", "status"])
    #expect(server.requests.allSatisfy { $0.token == nil })
}
