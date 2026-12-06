import Foundation
import Testing
@testable import LoopbackClient

// Mirrors server/internal/protocol/golden_test.go (SPEC P-10): every golden file must decode into its
// Swift type and re-encode to semantically identical JSON. A golden without a registry entry fails.

// MARK: - Golden files

private let goldenRoot: URL = URL(fileURLWithPath: #filePath)
    .deletingLastPathComponent() // LoopbackClientTests
    .deletingLastPathComponent() // Tests
    .deletingLastPathComponent() // app
    .deletingLastPathComponent() // repo root
    .appendingPathComponent("server/testdata/protocol")

private func goldenNames(_ sub: String) -> [String] {
    let dir = goldenRoot.appendingPathComponent(sub)
    let files = (try? FileManager.default.contentsOfDirectory(atPath: dir.path)) ?? []
    return files.filter { $0.hasSuffix(".json") }.map { String($0.dropLast(5)) }.sorted()
}

private func readGolden(_ sub: String, _ name: String) throws -> Data {
    try Data(contentsOf: goldenRoot.appendingPathComponent(sub).appendingPathComponent(name + ".json"))
}

// MARK: - Registries

private let typeRegistry: [String: any (Codable & Sendable).Type] = [
    "ClientRef": ClientRef.self,
    "OriginRef": OriginRef.self,
    "Origin": Origin.self,
    "Step": Step.self,
    "Exchange": Exchange.self,
    "ArtifactMeta": ArtifactMeta.self,
    "Submission": Submission.self,
    "Resume": Resume.self,
    "TimelineEvent": TimelineEvent.self,
    "SnoozeView": SnoozeView.self,
    "AlertView": AlertView.self,
    "ItemView": ItemView.self,
    "TaskOrigin": TaskOrigin.self,
    "TaskView": TaskView.self,
    "ClientView": ClientView.self,
    "FeishuView": FeishuView.self,
    "ResearchSourceView": ResearchSourceView.self,
    "ResearchCandidateSummary": ResearchCandidateSummary.self,
    "ResearchCandidateDetail": ResearchCandidateDetail.self,
    "ResearchBriefView": ResearchBriefView.self,
    "ResearchCandidatesSnapshot": ResearchCandidatesSnapshot.self,
    "ResearchChangedData": ResearchChangedData.self,
    "SourceView": SourceView.self,
    "Counts": Counts.self,
    "ServiceView": ServiceView.self,
    "Settings": Settings.self,
    "LogLine": LogLine.self,
    "Notify": Notify.self,
    "Route": Route.self,
]

/// Types the Go golden set covers (golden_test.go goldenTypes); each must have at least one sample.
private let typesRequiringGolden: Set<String> = [
    "ClientRef", "OriginRef", "Origin", "Step", "Exchange", "ArtifactMeta", "Submission", "Resume",
    "TimelineEvent", "ItemView", "TaskView", "ClientView", "SourceView", "Counts", "ServiceView",
    "Settings", "LogLine", "Notify", "Route",
    "ResearchSourceView", "ResearchCandidateSummary", "ResearchCandidateDetail",
    "ResearchBriefView", "ResearchCandidatesSnapshot", "ResearchChangedData",
]

private let enumRegistry: [String: [String]] = [
    "ClientViewState": rawValues(ClientViewState.self),
    "SourceViewType": ["manual", "cli", "feishu", "folo"],
    "ReportStatus": rawValues(ReportStatus.self),
    "PushKind": rawValues(PushKind.self),
    "Kind": rawValues(ItemKind.self),
    "State": rawValues(ItemState.self),
    "Group": rawValues(ItemGroup.self),
    "Trust": rawValues(Trust.self),
    "ContentTrust": rawValues(ContentTrust.self),
    "SourceType": ["manual", "cli", "feishu", "agent", "folo"],
    "SnoozeOption": rawValues(SnoozeOption.self),
    "AlertCode": rawValues(AlertCode.self),
    "StepStatus": rawValues(StepStatus.self),
    "OpenPolicy": rawValues(OpenPolicy.self),
    "ResumeTemplate": rawValues(ResumeTemplate.self),
    "CloseReason": rawValues(CloseReason.self),
    "ClientKind": rawValues(ClientKind.self),
    "ClientState": rawValues(ClientState.self),
    "SourceStatus": rawValues(SourceStatus.self),
    "ServiceMode": rawValues(ServiceMode.self),
    "LeaseEndReason": rawValues(LeaseEndReason.self),
    "UntrustedField": ["title", "summary", "origin.sender_label", "research.sources"],
    "TimelineType": rawValues(TimelineType.self),
    "NotifyCategory": rawValues(NotifyCategory.self),
    "WaitReason": rawValues(WaitReason.self),
    "TaskScope": rawValues(TaskScope.self),
    "AssignToKind": rawValues(AssignToKind.self),
    "ErrorCode": rawValues(ErrorCode.self),
    "Event": rawValues(EventName.self),
]

private func rawValues<E: CaseIterable & RawRepresentable>(_: E.Type) -> [String] where E.RawValue == String {
    E.allCases.map(\.rawValue)
}

// MARK: - JSON helpers

private struct GoldenFailure: Error, CustomStringConvertible {
    let description: String
    init(_ description: String) { self.description = description }
}

private func parse(_ data: Data) throws -> Any {
    try JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed])
}

private func serialize(_ value: Any) throws -> Data {
    try JSONSerialization.data(withJSONObject: value, options: [.fragmentsAllowed, .sortedKeys])
}

private func isBool(_ n: NSNumber) -> Bool {
    CFGetTypeID(n) == CFBooleanGetTypeID()
}

/// Semantic JSON equality: object key sets and values, array order, bools distinct from numbers,
/// numbers compared without conversion to Double. Returns the path of the first difference.
private func jsonDiff(_ a: Any, _ b: Any, path: String = "$") -> String? {
    switch (a, b) {
    case (is NSNull, is NSNull):
        return nil
    case let (x as NSNumber, y as NSNumber):
        if isBool(x) != isBool(y) { return "\(path): bool/number mismatch \(x) vs \(y)" }
        if isBool(x) { return x.boolValue == y.boolValue ? nil : "\(path): \(x) vs \(y)" }
        return x.compare(y) == .orderedSame ? nil : "\(path): \(x) vs \(y)"
    case let (x as String, y as String):
        return x == y ? nil : "\(path): \"\(x)\" vs \"\(y)\""
    case let (x as [Any], y as [Any]):
        if x.count != y.count { return "\(path): array length \(x.count) vs \(y.count)" }
        for (i, (l, r)) in zip(x, y).enumerated() {
            if let d = jsonDiff(l, r, path: "\(path)[\(i)]") { return d }
        }
        return nil
    case let (x as [String: Any], y as [String: Any]):
        let missing = Set(x.keys).subtracting(y.keys).sorted()
        let extra = Set(y.keys).subtracting(x.keys).sorted()
        if !missing.isEmpty || !extra.isEmpty {
            return "\(path): keys missing after round trip \(missing), unexpected \(extra)"
        }
        for key in x.keys.sorted() {
            if let d = jsonDiff(x[key]!, y[key]!, path: "\(path).\(key)") { return d }
        }
        return nil
    default:
        return "\(path): type mismatch \(type(of: a)) vs \(type(of: b))"
    }
}

/// Decodes `data` as `T`, re-encodes it, and checks semantic equality with the original.
@discardableResult
private func assertRoundTrip<T: Codable>(_: T.Type, _ data: Data, _ label: String) throws -> T {
    let value: T
    do {
        value = try JSONDecoder().decode(T.self, from: data)
    } catch {
        throw GoldenFailure("\(label): decode as \(T.self) failed: \(error)")
    }
    let encoded = try JSONEncoder().encode(value)
    if let diff = jsonDiff(try parse(data), try parse(encoded)) {
        throw GoldenFailure("\(label): round trip as \(T.self) differs at \(diff)\n  got: \(String(decoding: encoded, as: UTF8.self))")
    }
    return value
}

// MARK: - Tests

@Suite("Protocol goldens (SPEC P-10)")
struct GoldenTests {
    @Test("golden directory is present")
    func goldenDirectoryExists() {
        for sub in ["types", "events", "methods", "envelopes"] {
            #expect(!goldenNames(sub).isEmpty, "no goldens in \(sub) under \(goldenRoot.path)")
        }
    }

    @Test("types/*.json round-trip", arguments: goldenNames("types"))
    func types(name: String) throws {
        let typeName = String(name.split(separator: ".", maxSplits: 1)[0])
        let type = try #require(typeRegistry[typeName], "\(name): no Swift type registered for \(typeName)")
        try assertRoundTrip(type, try readGolden("types", name), name)
    }

    @Test("every registered type has a golden")
    func typesCovered() {
        let covered = Set(goldenNames("types").map { String($0.split(separator: ".", maxSplits: 1)[0]) })
        for typeName in typesRequiringGolden {
            #expect(covered.contains(typeName), "type \(typeName) has no golden sample")
        }
    }

    @Test("events/*.json round-trip", arguments: goldenNames("events"))
    func events(name: String) throws {
        let envelope = try assertRoundTrip(EventEnvelope.self, try readGolden("events", name), name)
        #expect(envelope.event == name)
        #expect(envelope.v == protocolVersion)
        if case .unknown = envelope.payload {
            Issue.record("\(name): event not registered in EventPayload")
        }
    }

    @Test("every event has a golden")
    func eventsCovered() {
        let covered = Set(goldenNames("events"))
        for event in EventName.allCases {
            #expect(covered.contains(event.rawValue), "event \(event.rawValue) has no golden sample")
        }
    }

    @Test("methods/*.json params and result round-trip", arguments: goldenNames("methods"))
    func methods(name: String) throws {
        // <method>.json 或 <method>@<variant>.json
        let methodName = String(name.split(separator: "@", maxSplits: 1)[0])
        let method = try #require(MethodName(rawValue: methodName), "\(name): unknown method \(methodName)")
        let pair = try #require(try parse(try readGolden("methods", name)) as? [String: Any], "\(name): not an object")
        #expect(Set(pair.keys) == ["params", "result"], "\(name): expected exactly params and result")
        let params = try serialize(try #require(pair["params"], "\(name): no params"))
        let result = try serialize(try #require(pair["result"], "\(name): no result"))
        try checkMethod(method.spec, params: params, result: result, label: name)
        if method.isMutation {
            #expect((pair["result"] as? [String: Any])?["cursor"] != nil, "\(name): mutation result without cursor")
        }
    }

    private func checkMethod<M: MethodSpec>(_: M.Type, params: Data, result: Data, label: String) throws {
        try assertRoundTrip(M.Params.self, params, "\(label).params")
        try assertRoundTrip(M.Result.self, result, "\(label).result")
    }

    @Test("every method has a golden")
    func methodsCovered() {
        #expect(MethodName.allCases.count == 64)
        #expect(RPC.specs.count == MethodName.allCases.count)
        let covered = Set(goldenNames("methods"))
        for method in MethodName.allCases {
            #expect(covered.contains(method.rawValue), "method \(method.rawValue) has no golden sample")
            #expect(RPC.specs[method]?.method == method)
            if method.isIdempotent { #expect(method.isMutation, "\(method.rawValue) idempotent but not mutation") }
        }
    }

    @Test("envelopes/*.json round-trip", arguments: goldenNames("envelopes"))
    func envelopes(name: String) throws {
        let data = try readGolden("envelopes", name)
        if name.hasPrefix("request.") {
            let method = try #require(MethodName(rawValue: String(name.dropFirst("request.".count))), "\(name): unknown method")
            try checkRequest(method.spec, data: data, method: method, label: name)
        } else if name.hasPrefix("response.ok.") {
            let method = try #require(MethodName(rawValue: String(name.dropFirst("response.ok.".count))), "\(name): unknown method")
            try checkOK(method.spec, data: data, label: name)
        } else if name.hasPrefix("response.error.") {
            let envelope = try assertRoundTrip(ResponseEnvelope<JSONValue>.self, data, name)
            #expect(!envelope.ok && envelope.result == nil)
            let error = try #require(envelope.error, "\(name): no error")
            #expect("response.error.\(error.code.rawValue)" == name)
            #expect(error.retryable == error.code.retryable)
        } else {
            Issue.record("\(name): unknown envelope golden")
        }
    }

    private func checkRequest<M: MethodSpec>(_: M.Type, data: Data, method: MethodName, label: String) throws {
        let envelope = try assertRoundTrip(RequestEnvelope<M.Params>.self, data, label)
        #expect(envelope.method == method)
        #expect(envelope.v == protocolVersion)
    }

    private func checkOK<M: MethodSpec>(_: M.Type, data: Data, label: String) throws {
        let envelope = try assertRoundTrip(ResponseEnvelope<M.Result>.self, data, label)
        #expect(envelope.ok && envelope.error == nil && envelope.result != nil)
    }

    @Test("enums.json matches Swift enums")
    func enums() throws {
        let golden = try #require(try parse(try readGolden("", "enums")) as? [String: [String]])
        for (name, values) in golden {
            let swift = try #require(enumRegistry[name], "enum \(name) in enums.json has no Swift counterpart")
            #expect(Set(swift) == Set(values), "enum \(name): golden \(values.sorted()) vs swift \(swift.sorted())")
            #expect(swift.count == values.count, "enum \(name): duplicate values")
        }
        for name in enumRegistry.keys {
            #expect(golden[name] != nil, "Swift enum \(name) is not listed in enums.json")
        }
    }

    @Test("errors.json matches ErrorCode.retryable and exitCode")
    func errors() throws {
        let golden = try #require(try parse(try readGolden("", "errors")) as? [String: [String: Any]])
        let retryable = try #require(golden["retryable"] as? [String: Bool])
        let exitCode = try #require(golden["exit_code"] as? [String: Int])
        #expect(retryable.count == ErrorCode.allCases.count)
        #expect(exitCode.count == ErrorCode.allCases.count)
        for code in ErrorCode.allCases {
            #expect(retryable[code.rawValue] == code.retryable, "\(code.rawValue) retryable")
            #expect(exitCode[code.rawValue] == code.exitCode, "\(code.rawValue) exit code")
        }
    }

    @Test("JSON `true` decodes as bool and `30` as number in Settings")
    func settingValueKinds() throws {
        let settings = try JSONDecoder().decode(Settings.self, from: Data(#"{"a":true,"b":30,"c":1.5,"d":"x","e":0}"#.utf8))
        #expect(settings["a"] == .bool(true))
        #expect(settings["b"] == .int(30))
        #expect(settings["c"] == .double(1.5))
        #expect(settings["d"] == .string("x"))
        #expect(settings["e"] == .int(0))
        let value = try JSONDecoder().decode(JSONValue.self, from: Data(#"[true,1,0,null]"#.utf8))
        #expect(value == .array([.bool(true), .integer(1), .integer(0), .null]))
    }

    @Test("required-but-nullable keys must be present; nil encodes as null")
    func nullable() throws {
        let missing = Data(#"{"template":"codex","session_id":"s"}"#.utf8)
        #expect(throws: DecodingError.self) { try JSONDecoder().decode(Resume.self, from: missing) }
        let encoded = try JSONEncoder().encode(Resume(template: .codex, sessionID: "s", cwd: nil))
        let object = try #require(try parse(encoded) as? [String: Any])
        #expect(object["cwd"] is NSNull)
        let optional = try #require(try parse(try JSONEncoder().encode(OriginRef())) as? [String: Any])
        #expect(optional.isEmpty)
    }

    @Test("Time keeps the wire string and parses the instant")
    func time() throws {
        let t = try JSONDecoder().decode(Time.self, from: Data(#""2026-12-01T08:05:30.250Z""#.utf8))
        #expect(t.rawValue == "2026-12-01T08:05:30.250Z")
        let date = try #require(t.date)
        #expect(Time(date).rawValue == "2026-12-01T08:05:30.250Z")
        #expect(Time(rawValue: "2026-12-01T08:00:00Z").date != nil)
        #expect(String(decoding: try JSONEncoder().encode(t), as: UTF8.self) == #""2026-12-01T08:05:30.250Z""#)
    }

    @Test("ItemState.group follows SPEC §5.1/§5.2")
    func stateGroups() {
        #expect(ItemState.awaitingReview.group == .need)
        #expect(ItemState.inProgress.group == .running)
        #expect(ItemState.resolved.group == .hidden)
    }
}

@Test("invalid §6.4 payloads fail Swift decoding")
func rejectsInvalidWireTypes() throws {
    let fixtures = try #require(try parse(Data(contentsOf: goldenRoot.appendingPathComponent("invalid.json"))) as? [[String: Any]])
    #expect(!fixtures.isEmpty)
    for fixture in fixtures {
        let base = try #require(fixture["base"] as? String)
        let name = try #require(fixture["type"] as? String)
        let type = try #require(typeRegistry[name])
        var object = try #require(try parse(readGolden("types", base)) as? [String: Any])
        if let key = fixture["remove"] as? String { object.removeValue(forKey: key) }
        for (key, value) in fixture["set"] as? [String: Any] ?? [:] { object[key] = value }
        let bytes = try serialize(object)
        #expect(throws: (any Error).self) { try JSONDecoder().decode(type, from: bytes) }
    }
}

// The app never opens the CLI's credential file. This test-only schema covers the shared §7.1 fixture.
@Test("CLI credential golden round-trips")
func credentialFileGolden() throws {
    struct Entry: Codable, Sendable {
        let kind: ClientKind
        let token: String
        let client_id: String
        let credential_gen: Int
    }
    struct File: Codable, Sendable {
        let version: Int
        let instances: [String: [String: Entry]]
    }
    let file = try assertRoundTrip(File.self, readGolden("cli", "credentials"), "credentials")
    #expect(file.version == 1)
}
