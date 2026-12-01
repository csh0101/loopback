import Foundation

@testable import LoopbackClient

/// Minimal valid protocol values for the client tests (SPEC §6.4). Every optional field that the
/// protocol requires to be present is present; nullable fields stay `null`.
enum Fixtures {
    static func time(_ seconds: Int) -> Time {
        let date = Date(timeIntervalSince1970: 1_766_000_000 + Double(seconds))
        return Time(date)
    }

    static let now = time(0)

    static func origin(sourceType: SourceType = .manual) -> Origin {
        Origin(
            sourceID: nil,
            sourceType: sourceType,
            channelLabel: "手动",
            senderLabel: nil,
            url: nil,
            ref: nil,
            trust: .owner,
            contentTrust: .owner,
            receivedAt: now
        )
    }

    static func item(
        id: ItemID,
        state: ItemState = .todo,
        group: ItemGroup = .need,
        title: String = "事项",
        enteredAt seconds: Int = 0,
        version: Int = 1
    ) -> ItemView {
        ItemView(
            id: id,
            kind: .task,
            state: state,
            group: group,
            title: title,
            summary: "",
            origin: origin(),
            assignee: nil,
            holder: nil,
            executor: nil,
            round: 1,
            plan: [],
            progressText: "",
            progressAt: nil,
            progressRev: 0,
            question: nil,
            reworkFeedback: nil,
            submissions: [],
            resume: nil,
            snooze: nil,
            waitOnLabel: nil,
            alert: nil,
            tracked: false,
            eligibilityLabel: nil,
            closeReason: nil,
            createdAt: now,
            updatedAt: now,
            stateEnteredAt: now,
            groupEnteredAt: time(seconds),
            closedAt: nil,
            version: version
        )
    }

    static func client(id: String = "cli_1", name: String = "cindy", state: ClientViewState = .approved) -> ClientView {
        ClientView(
            id: id,
            kind: .agent,
            name: name,
            displayName: name,
            letter: "C",
            state: state,
            online: true,
            lastSeenAt: now,
            heldCount: 0,
            trackedOpenCount: 0,
            createdAt: now,
            approvedAt: now
        )
    }

    static func source(id: String = "src_manual", status: String = "ok") -> SourceView {
        SourceView(
            id: id,
            type: .manual,
            displayName: "手动",
            letter: "M",
            status: status,
            statusMessage: "",
            lastEventAt: now,
            routable: true,
            config: [:],
            feishu: nil
        )
    }

    static func service(accepting: Bool = true, mode: ServiceMode = .normal) -> ServiceView {
        ServiceView(accepting: accepting, mode: mode, degradedReason: nil, serverVersion: "0.1.0")
    }

    static func counts(need: Int = 0, pending: Int = 0, running: Int = 0, later: Int = 0) -> Counts {
        Counts(need: need, pending: pending, running: running, later: later)
    }

    static func meta(
        clients: [ClientView] = [client()],
        sources: [SourceView] = [source()],
        routes: [Route] = [Route(sourceID: "src_manual", clientID: "cli_1")],
        settings: Settings = ["service.accepting": .bool(true)],
        service: ServiceView = service(),
        log: [LogLine] = [LogLine(at: now, text: "启动")]
    ) -> SnapshotMetaData {
        SnapshotMetaData(
            clients: clients,
            sources: sources,
            routes: routes,
            settings: settings,
            service: service,
            log: log
        )
    }

    static func snapshotEvents(
        rev: Int,
        items: [[ItemView]],
        meta: SnapshotMetaData = meta(),
        counts: Counts = counts()
    ) -> [Data] {
        var frames: [Data] = [
            Wire.event(.snapshotBegin(SnapshotBeginData(rev: rev, counts: counts)), seq: rev)
        ]
        for chunk in items {
            frames.append(Wire.event(.snapshotItems(SnapshotItemsData(items: chunk)), seq: rev))
        }
        frames.append(Wire.event(.snapshotMeta(meta), seq: rev))
        frames.append(Wire.event(.snapshotEnd(SnapshotEndData(rev: rev)), seq: rev))
        return frames
    }

    /// Repository root, from this file's path: app/Tests/LoopbackClientTests/Fixtures.swift.
    static let repositoryRoot: URL = {
        var url = URL(fileURLWithPath: #filePath)
        for _ in 0..<4 { url.deleteLastPathComponent() }
        return url
    }()

    static func golden(_ relativePath: String) throws -> Data {
        try Data(contentsOf: repositoryRoot.appendingPathComponent("server/testdata/protocol").appendingPathComponent(relativePath))
    }
}

/// A temporary directory per test: socket path, `ui.token`, and anything the test needs.
struct TestSandbox: Sendable {
    let directory: String

    init() throws {
        directory = "/tmp/loopback-p06-" + UUID().uuidString.prefix(8)
        try FileManager.default.createDirectory(
            atPath: directory,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
    }

    var dataDir: String { directory + "/data" }

    func makeDataDir(token: String = "ui-token-test") throws -> String {
        let dir = dataDir
        try FileManager.default.createDirectory(
            atPath: dir,
            withIntermediateDirectories: true,
            attributes: [.posixPermissions: 0o700]
        )
        try replaceToken(with: Data(token.utf8))
        return dir
    }

    func replaceToken(with data: Data) throws {
        let temporary = dataDir + "/" + UUID().uuidString
        defer { try? FileManager.default.removeItem(atPath: temporary) }
        try data.write(to: URL(fileURLWithPath: temporary))
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: temporary)
        guard rename(temporary, dataDir + "/ui.token") == 0 else {
            throw NSError(domain: NSPOSIXErrorDomain, code: Int(errno))
        }
    }

    func paths(socketPath: String, diagnosticSocketPath: String? = nil) -> LoopbackPaths {
        let dataDir = (try? makeDataDir()) ?? directory
        return LoopbackPaths(
            dataDir: dataDir,
            socketPath: socketPath,
            uiTokenPath: dataDir + "/ui.token",
            configDir: nil,
            diagnosticSocketPath: diagnosticSocketPath ?? directory + "/diag/d.sock"
        )
    }

    func cleanup() {
        try? FileManager.default.removeItem(atPath: directory)
    }
}

/// Polls a condition on the main actor until it holds or the timeout expires.
@MainActor
func waitUntil(timeout: TimeInterval = 5, _ condition: @MainActor () -> Bool) async -> Bool {
    let deadline = Date().addingTimeInterval(timeout)
    while Date() < deadline {
        if condition() { return true }
        try? await Task.sleep(for: .milliseconds(10))
    }
    return condition()
}
