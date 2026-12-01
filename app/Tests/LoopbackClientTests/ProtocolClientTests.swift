import Foundation
import Testing

@testable import LoopbackClient

// A-01 (SPEC §19.10): the protocol client — snapshot assembly, delta application (AM-002), the
// connection lifecycle (§18.12), the client-side uid check (P-09), hello negotiation (P-15), the line
// limit (P-01), blocking methods on their own connection (§6.1), and the AM-003 diagnostic socket.

private func statusResult(mode: ServiceMode = .normal, reason: String? = nil) -> StatusResult {
    StatusResult(healthy: mode == .normal, mode: mode, degradedReason: reason, serverVersion: "0.1.0", uptimeS: 42)
}

@MainActor
private func startClient(
    sandbox: TestSandbox,
    socketPath: String,
    diagnosticSocketPath: String? = nil,
    expectedServerUID: UInt32? = nil,
    model: LoopbackModel
) async -> LoopbackAppClient {
    let options = LoopbackConnectionOptions(
        paths: sandbox.paths(socketPath: socketPath, diagnosticSocketPath: diagnosticSocketPath),
        clientVersion: "0.1.0",
        expectedServerUID: expectedServerUID
    )
    let client = LoopbackAppClient(
        options: options,
        model: model,
        backoff: ReconnectBackoff(initial: .milliseconds(20), maximum: .milliseconds(100))
    )
    await client.start()
    return client
}

/// The script every happy-path test starts from: `hello` negotiates, `subscribe` streams its frames.
private func happyScript(
    rev: Int,
    items: [[ItemView]],
    counts: Counts = Fixtures.counts(),
    meta: SnapshotMetaData = Fixtures.meta()
) -> @Sendable (FakeServer.Request) -> FakeServer.Reply {
    { request in
        switch request.method {
        case "hello":
            return .init(frames: [Wire.hello(id: request.id)])
        case "subscribe":
            return .init(frames: [Wire.subscribeOK(id: request.id)] + Fixtures.snapshotEvents(
                rev: rev,
                items: items,
                meta: meta,
                counts: counts
            ))
        default:
            return .init()
        }
    }
}

@Suite("A-01 协议客户端")
struct ProtocolClientTests {
    @Test("A-01 / P-10S: 金样例经快照拼装进入模型")
    @MainActor
    func goldenItemThroughModel() throws {
        let item = try JSONDecoder().decode(ItemView.self, from: Fixtures.golden("types/ItemView.full.json"))
        let client = try JSONDecoder().decode(ClientView.self, from: Fixtures.golden("types/ClientView.full.json"))
        let source = try JSONDecoder().decode(SourceView.self, from: Fixtures.golden("types/SourceView.full.json"))

        var accumulator = SnapshotAccumulator()
        let rev = 31
        var frames: [EventEnvelope] = [
            EventEnvelope(seq: rev, payload: .snapshotBegin(SnapshotBeginData(rev: rev, counts: Fixtures.counts(need: 1)))),
            EventEnvelope(seq: rev, payload: .snapshotItems(SnapshotItemsData(items: [item]))),
            EventEnvelope(seq: rev, payload: .snapshotMeta(Fixtures.meta(clients: [client], sources: [source]))),
            EventEnvelope(seq: rev, payload: .snapshotEnd(SnapshotEndData(rev: rev))),
        ]
        // Round-trip through the wire format the subscriber actually receives.
        frames = try frames.map { try JSONDecoder().decode(EventEnvelope.self, from: JSONEncoder().encode($0)) }

        var snapshot: LoopbackSnapshot?
        for frame in frames {
            if case .snapshot(let produced, _) = accumulator.feed(frame) { snapshot = produced }
        }

        let model = LoopbackModel()
        let produced = try #require(snapshot)
        model.replace(with: produced)
        #expect(model.rev == rev)
        #expect(model.item(id: item.id) == item)
        #expect(model.clients.first?.id == client.id)
        #expect(model.sources.first?.id == source.id)
        #expect(model.isStale == false)
    }

    @Test("A-01: 快照分片拼装后整体替换模型")
    @MainActor
    func snapshotAssembly() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let need = Fixtures.item(id: "task_001", title: "需要你", enteredAt: 10)
        let pending = Fixtures.item(id: "task_002", state: .pending, group: .pending, title: "待领取", enteredAt: 20)
        server.script = happyScript(
            rev: 7,
            items: [[need], [pending]],
            counts: Fixtures.counts(need: 1, pending: 1)
        )
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.connection == .connected })
        #expect(await waitUntil { model.items.count == 2 })
        #expect(model.rev == 7)
        #expect(model.counts.need == 1)
        #expect(model.counts.pending == 1)
        #expect(model.snapshot.clients.count == 1)
        #expect(model.snapshot.sources.count == 1)
        #expect(model.snapshot.routes.count == 1)
        #expect(model.snapshot.settings["service.accepting"] == .bool(true))
        #expect(model.need.map(\.id) == ["task_001"])
        #expect(model.pending.map(\.id) == ["task_002"])
        #expect(model.isStale == false)
        #expect(model.serverVersion == "0.1.0")
    }

    @Test("A-01: 同一事务的多条增量共享 seq，全部按顺序应用（AM-002）")
    @MainActor
    func deltasShareSequence() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let base = Fixtures.item(id: "task_001", title: "基础", enteredAt: 10)
        let second = Fixtures.item(id: "task_002", title: "新增一", enteredAt: 20)
        let third = Fixtures.item(id: "task_003", title: "新增二", enteredAt: 30)
        let stale = Fixtures.item(id: "task_004", title: "快照已包含", enteredAt: 40)
        let counts = Fixtures.counts(need: 3)

        server.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id)])
            case "subscribe":
                var frames = [Wire.subscribeOK(id: request.id)]
                frames += Fixtures.snapshotEvents(rev: 5, items: [[base]], counts: Fixtures.counts(need: 1))
                // One transaction (seq 6) produces three events that must all be applied...
                frames.append(Wire.event(.itemUpserted(ItemUpsertedData(item: second)), seq: 6))
                frames.append(Wire.event(.itemUpserted(ItemUpsertedData(item: third)), seq: 6))
                frames.append(Wire.event(.countsChanged(CountsChangedData(counts: counts)), seq: 6))
                // ...and a second transaction (seq 7) may repeat the same item.
                frames.append(Wire.event(.itemUpserted(ItemUpsertedData(item: second)), seq: 7))
                // seq <= rev is already in the snapshot and must be dropped (§6.6, AM-002).
                frames.append(Wire.event(.itemUpserted(ItemUpsertedData(item: stale)), seq: 5))
                return .init(frames: frames)
            default:
                return .init()
            }
        }
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }

        // counts.changed 是同一事务里的另一帧，事项和计数都到齐再断言（P08 评审发现的偶发失败）。
        #expect(await waitUntil { model.items.count == 3 && model.counts.need == 3 })
        #expect(model.items["task_001"] != nil)
        #expect(model.items["task_002"] != nil)
        #expect(model.items["task_003"] != nil)
        #expect(model.items["task_004"] == nil)
        #expect(model.rev == 5)
    }

    @Test("A-01: item.removed 与 client/source/routes 增量")
    @MainActor
    func removalDeltas() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let first = Fixtures.item(id: "task_001", enteredAt: 10)
        let second = Fixtures.item(id: "task_002", enteredAt: 20)
        let other = Fixtures.client(id: "cli_2", name: "codex")
        let newSource = Fixtures.source(id: "src_feishu", status: "auth_failed")

        server.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id)])
            case "subscribe":
                var frames = [Wire.subscribeOK(id: request.id)]
                frames += Fixtures.snapshotEvents(rev: 3, items: [[first, second]])
                frames.append(Wire.event(.itemRemoved(ItemRemovedData(itemID: "task_001")), seq: 4))
                frames.append(Wire.event(.clientUpserted(ClientUpsertedData(client: other)), seq: 4))
                frames.append(Wire.event(.clientRemoved(ClientRemovedData(clientID: "cli_1")), seq: 4))
                frames.append(Wire.event(.sourceUpserted(SourceUpsertedData(source: newSource)), seq: 4))
                frames.append(Wire.event(.routesChanged(RoutesChangedData(routes: [])), seq: 4))
                return .init(frames: frames)
            default:
                return .init()
            }
        }
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.sources.count == 2 })
        #expect(model.rev == 3)
        #expect(model.items["task_001"] == nil)
        #expect(model.items["task_002"] != nil)
        #expect(model.clients.map(\.id) == ["cli_2"])
        #expect(model.sources.map(\.id).sorted() == ["src_feishu", "src_manual"])
        #expect(model.routes.isEmpty)
        #expect(model.unhealthySources.map(\.id) == ["src_feishu"])
    }

    @Test("A-01: 断线后模型置灰，重连后以新快照整体替换")
    @MainActor
    func reconnectReplacesModel() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let before = Fixtures.item(id: "task_001", title: "断线前", enteredAt: 10)
        let after = Fixtures.item(id: "task_002", title: "断线后", enteredAt: 20)

        let subscriptionCount = Counter()
        server.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id)])
            case "subscribe":
                let index = subscriptionCount.increment()
                var frames = [Wire.subscribeOK(id: request.id)]
                if index == 1 {
                    // First subscription: one snapshot, then the service goes away (§18.12).
                    frames += Fixtures.snapshotEvents(rev: 5, items: [[before]])
                    return .init(frames: frames, close: true)
                }
                frames += Fixtures.snapshotEvents(rev: 9, items: [[after]])
                return .init(frames: frames)
            default:
                return .init()
            }
        }
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.items["task_001"] != nil })
        // After the reconnect the old item is gone: the model was replaced, not merged.
        #expect(await waitUntil { model.items["task_002"] != nil })
        #expect(model.items["task_001"] == nil)
        #expect(model.rev == 9)
        #expect(model.connection == .connected)
        #expect(model.isStale == false)
        #expect(await waitUntil { server.requests(method: "subscribe").count >= 2 })
    }

    @Test("A-01: 断线期间列表过期（灰显）")
    @MainActor
    func staleWhileReconnecting() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let item = Fixtures.item(id: "task_001", enteredAt: 10)
        let subscriptionCount = Counter()
        server.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id)])
            case "subscribe":
                let index = subscriptionCount.increment()
                if index == 1 {
                    var frames = [Wire.subscribeOK(id: request.id)]
                    frames += Fixtures.snapshotEvents(rev: 5, items: [[item]])
                    return .init(frames: frames, close: true)
                }
                // Later subscriptions never answer: the client stays in the reconnect phase.
                return .init()
            default:
                return .init()
            }
        }
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }

        #expect(await waitUntil { model.items["task_001"] != nil })
        #expect(await waitUntil { model.isStale })
        #expect(model.connection != .connected)
        #expect(model.items["task_001"] != nil)
    }

    @Test("A-01: 阻塞方法使用独立连接，普通方法复用会话连接（§6.1）")
    @MainActor
    func blockingMethodUsesOwnConnection() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let item = Fixtures.item(id: "task_001", enteredAt: 10)
        server.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id)])
            case "subscribe":
                return .init(frames: [Wire.subscribeOK(id: request.id)] + Fixtures.snapshotEvents(rev: 3, items: [[item]]))
            case "clients.wait_approval":
                return .init(frames: [Wire.success(id: request.id, ClientsWaitApprovalResult(state: .pending))])
            case "status":
                return .init(frames: [Wire.success(id: request.id, statusResult())])
            default:
                return .init()
            }
        }
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }
        #expect(await waitUntil { model.connection == .connected })

        let connectionsAfterSession = server.connectionCount
        let status = try await client.request(.status, params: EmptyParams(), as: StatusResult.self)
        #expect(status.serverVersion == "0.1.0")
        #expect(server.connectionCount == connectionsAfterSession)

        let approval = try await client.request(
            .clientsWaitApproval,
            params: ClientsWaitApprovalParams(timeoutS: 30),
            as: ClientsWaitApprovalResult.self
        )
        #expect(approval.state == .pending)
        #expect(await waitUntil { server.connectionCount == connectionsAfterSession + 1 })
    }

    @Test("A-01: UNAUTHENTICATED 时重读 token 并重试一次（§16 F17）")
    @MainActor
    func retriesOnceAfterUnauthenticated() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }

        let item = Fixtures.item(id: "task_001", enteredAt: 10)
        let counter = Counter()
        server.script = { request in
            switch request.method {
            case "hello":
                return .init(frames: [Wire.hello(id: request.id)])
            case "subscribe":
                return .init(frames: [Wire.subscribeOK(id: request.id)] + Fixtures.snapshotEvents(rev: 3, items: [[item]]))
            case "notify.ack":
                if counter.increment() == 1 {
                    do { try Data("rotated-token".utf8).write(to: URL(fileURLWithPath: sandbox.dataDir + "/ui.token"), options: .atomic) }
                    catch { Issue.record("token fixture write failed: \(error)") }
                    return .init(frames: [Wire.failure(id: request.id, code: .unauthenticated, message: "旧 token")])
                }
                return .init(frames: [Wire.success(id: request.id, EmptyParams())])
            default:
                return .init()
            }
        }
        server.start()

        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }
        #expect(await waitUntil { model.connection == .connected })

        try await client.acknowledge(ids: ["notice-1"])
        #expect(counter.value == 2)
        #expect(server.requests(method: "notify.ack").map(\.token) == ["ui-token-test", "rotated-token"])
    }
}

/// A tiny thread-safe counter for scripted servers.
final class Counter: @unchecked Sendable {
    private let lock = NSLock()
    private var count = 0

    func increment() -> Int {
        lock.lock()
        defer { lock.unlock() }
        count += 1
        return count
    }

    var value: Int {
        lock.lock()
        defer { lock.unlock() }
        return count
    }
}

@Test("A-01 重复 begin 后关闭订阅，旧帧不能覆盖重连快照")
@MainActor
func invalidSnapshotRestartsStream() async throws {
    let sandbox = try TestSandbox()
    let server = try FakeServer(directory: sandbox.directory + "/sock")
    defer { server.stop(); sandbox.cleanup() }
    let attempts = Counter()
    server.script = { request in
        if request.method == "hello" { return .init(frames: [Wire.hello(id: request.id)]) }
        guard request.method == "subscribe" else { return .init() }
        let first = attempts.increment() == 1
        var frames = Fixtures.snapshotEvents(rev: first ? 999 : 10, items: [])
        if first { frames.insert(frames[0], at: 1) }
        return .init(frames: [Wire.subscribeOK(id: request.id)] + frames)
    }
    server.start()
    let model = LoopbackModel()
    let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
    #expect(await waitUntil { model.rev == 10 && !model.isStale })
    await client.reportServiceDisabled(true)
    #expect(model.connection == .serviceDisabled && model.isStale)
    await client.reportServiceDisabled(false)
    #expect(await waitUntil { model.connection == .connected && !model.isStale })
    await client.stop()
}

@Test("F17 订阅连续拒绝两次后停下并提示重启")
@MainActor
func subscribeAuthenticationFailureStops() async throws {
    let sandbox = try TestSandbox()
    let server = try FakeServer(directory: sandbox.directory + "/sock")
    defer { server.stop(); sandbox.cleanup() }
    server.script = { request in
        request.method == "hello" ? .init(frames: [Wire.hello(id: request.id)])
            : .init(frames: [Wire.failure(id: request.id, code: .unauthenticated, message: "changed")])
    }
    server.start()
    let model = LoopbackModel()
    let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
    #expect(await waitUntil { model.lastErrorMessage == "无法验证身份，请重启回环" })
    try await Task.sleep(for: .milliseconds(100))
    #expect(server.requests(method: "subscribe").count == 2)
    await client.stop()
}
