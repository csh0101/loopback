import Foundation
import Testing
@testable import LoopbackClient

// AM-041 W0 wire-contract checks only. These tests do not claim research UI or server behavior.
@Suite("AM-041 research protocol")
struct ResearchProtocolTests {
    @Test("hello and subscribe keep legacy absence and explicit research declaration")
    func capabilityDeclarations() throws {
        let oldClient = HelloClient(kind: "app", version: "1")
        let oldObject = try #require(try JSONSerialization.jsonObject(with: JSONEncoder().encode(oldClient)) as? [String: Any])
        #expect(oldObject["features"] == nil)

        let newClient = try JSONDecoder().decode(HelloClient.self, from: Data(#"{"kind":"cli","version":"1","features":["research"]}"#.utf8))
        #expect(newClient.features == ["research"])
        let emptySubscribe = try JSONDecoder().decode(SubscribeParams.self, from: Data(#"{}"#.utf8))
        #expect(emptySubscribe.features == nil)
        let researchSubscribe = try JSONDecoder().decode(SubscribeParams.self, from: Data(#"{"features":["research"]}"#.utf8))
        #expect(researchSubscribe.features == ["research"])
        let encodedEmpty = try JSONEncoder().encode(emptySubscribe)
        #expect(try JSONSerialization.jsonObject(with: encodedEmpty) as? [String: Any] != nil)
    }

    @Test("research.list summary and detail keep separate shapes")
    func listShapes() throws {
        let summaryData = Data(#"{"candidates":[],"total_count":0,"truncated":false}"#.utf8)
        let summary = try JSONDecoder().decode(ResearchListResult.self, from: summaryData)
        #expect(summary.candidates?.isEmpty == true)
        #expect(summary.candidate == nil)
        #expect(try JSONSerialization.jsonObject(with: JSONEncoder().encode(summary)) as? [String: Any] != nil)

        let detailData = Data(#"{"candidate":{"id":"rc_1","title":"t","version":1,"favorite_count":2,"duplicate_count":0,"first_seen_at":"2026-12-06T01:30:00.000Z","last_added_at":"2026-12-06T01:30:00.000Z","favorites":[],"sources_omitted":2},"total_count":1,"truncated":false}"#.utf8)
        let detail = try JSONDecoder().decode(ResearchListResult.self, from: detailData)
        #expect(detail.candidate?.sourcesOmitted == 2)
        #expect(detail.candidates == nil)
    }

    @Test("research brief is optional and new enum values decode")
    func researchViewsAndEnums() throws {
        #expect(SourceType(rawValue: "folo") == .folo)
        #expect(SourceViewType(rawValue: "folo") == .folo)
        #expect(UntrustedField(rawValue: "research.sources") == .researchSources)
        // 默认解码保持闭集校验；App 的显式宽松解码只保留未知原值，不替代服务端过滤。
        #expect(throws: DecodingError.self) {
            _ = try JSONDecoder().decode(SourceViewType.self, from: Data(#""agent""#.utf8))
        }
        let futureSource = try LoopbackDecoder.make().decode(SourceViewType.self, from: Data(#""future_source""#.utf8))
        #expect(futureSource.rawValue == "future_source" && !futureSource.isKnown)
        let futureUntrusted = try LoopbackDecoder.make().decode(UntrustedField.self, from: Data(#""research.future""#.utf8))
        #expect(futureUntrusted.rawValue == "research.future" && !futureUntrusted.isKnown)
        let taskData = Data(#"{"id":"task_1","state":"pending","round":1,"title":"q","summary":"","untrusted_fields":["research.sources"],"origin":{"source_type":"folo","channel_label":"Folo","sender_label":null,"url":null,"ref":{"key":"rc_1"},"trust":"owner"},"assignee":null,"held_by_me":false,"plan":[],"progress_text":"","exchanges":[],"rework_feedback":null,"previous_submission":null,"created_at":"2026-12-06T01:30:00.000Z"}"#.utf8)
        let task = try JSONDecoder().decode(TaskView.self, from: taskData)
        #expect(task.research == nil)
        let encoded = try JSONEncoder().encode(task)
        #expect(try JSONSerialization.jsonObject(with: encoded) as? [String: Any] != nil)
    }

    @Test("timeline research keys reject wrong scalar and artifact shapes")
    func timelineResearchKeys() throws {
        let valid = Data(#"{"seq":1,"at":"2026-12-06T01:30:00.000Z","actor":"user","type":"item.created","text":"created","data":{"reason":"folo_research","candidate_id":"rc_1","favorites":3,"duplicates":1,"sources_used":2,"sources_omitted":1,"artifacts":[]}}"#.utf8)
        let event = try JSONDecoder().decode(TimelineEvent.self, from: valid)
        #expect(event.data["candidate_id"]?.stringValue == "rc_1")
        #expect(event.data["sources_used"]?.intValue == 2)
        for json in [
            #"{"seq":1,"at":"2026-12-06T01:30:00.000Z","actor":"user","type":"item.created","text":"created","data":{"favorites":-1}}"#,
            #"{"seq":1,"at":"2026-12-06T01:30:00.000Z","actor":"user","type":"item.created","text":"created","data":{"sources_used":"2"}}"#,
            #"{"seq":1,"at":"2026-12-06T01:30:00.000Z","actor":"user","type":"item.created","text":"created","data":{"artifacts":[{"id":1,"sha256":"x"}]}}"#,
        ] {
            #expect(throws: DecodingError.self) { try JSONDecoder().decode(TimelineEvent.self, from: Data(json.utf8)) }
        }
    }

    @Test("research.changed decodes but does not add a fifth snapshot event")
    func researchEvent() throws {
        let data = Data(#"{"v":1,"event":"research.changed","seq":9,"data":{"candidates":[],"total_count":0,"truncated":false}}"#.utf8)
        let envelope = try JSONDecoder().decode(EventEnvelope.self, from: data)
        guard case .researchChanged(let changed) = envelope.payload else {
            Issue.record("research.changed must be typed, not unknown")
            return
        }
        #expect(changed.totalCount == 0)
        #expect(EventName.allCases.filter { $0.rawValue.hasPrefix("snapshot.") }.count == 4)
        var snapshot = LoopbackSnapshot.empty
        #expect(snapshot.apply(event: envelope.payload, seq: 9) == .applied)
        #expect(snapshot.researchCandidates.isEmpty)
        #expect(snapshot.researchTotalCount == 0 && !snapshot.researchTruncated)
    }

    @Test("AM-041 App 运行时在 hello 与 subscribe 声明 research")
    @MainActor
    func appRuntimeDeclaresResearch() async throws {
        let sandbox = try TestSandbox()
        let server = try FakeServer(directory: sandbox.directory + "/sock")
        defer { server.stop(); sandbox.cleanup() }
        server.script = { request in
            switch request.method {
            case "hello": return .init(frames: [Wire.hello(id: request.id, features: [featureResearch])])
            case "subscribe": return .init(frames: [Wire.subscribeOK(id: request.id)] + Fixtures.snapshotEvents(rev: 1, items: [], counts: Fixtures.counts()))
            default: return .init()
            }
        }
        server.start()
        let model = LoopbackModel()
        let client = await startClient(sandbox: sandbox, socketPath: server.socketPath, model: model)
        defer { Task { await client.stop() } }
        #expect(await waitUntil { model.connection == .connected })
        #expect(model.researchEnabled)
        let hello = try #require(server.requests(method: "hello").first)
        guard case .object(let params)? = hello.params,
              case .object(let client)? = params["client"], case .array(let features)? = client["features"] else {
            Issue.record("hello.params.client.features 缺失")
            return
        }
        #expect(features.contains(.string(featureResearch)))
        let subscribe = try #require(server.requests(method: "subscribe").first)
        guard case .object(let subscribeParams)? = subscribe.params, case .array(let subscribeFeatures)? = subscribeParams["features"] else {
            Issue.record("subscribe.params.features 缺失")
            return
        }
        #expect(subscribeFeatures.contains(.string(featureResearch)))
    }
}
