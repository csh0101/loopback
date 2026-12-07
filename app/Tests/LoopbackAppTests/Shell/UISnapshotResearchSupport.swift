import Foundation
import LoopbackClient
@testable import LoopbackApp

/// W2 研究场景使用的离线发送器：只回答详情、成果路径和候选详情；任何写入都不会到达真实服务。
actor UISnapshotHarnessSender: PopoverCommandSending {
    private var candidate: ResearchCandidateDetail?
    private var items: [ItemView] = []
    private var paths: [String: String] = [:]

    func configure(candidate: ResearchCandidateDetail, items: [ItemView], paths: [String: String]) {
        self.candidate = candidate
        self.items = items
        self.paths = paths
    }

    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        let data = try JSONEncoder().encode(params)
        let result: any Encodable
        switch method {
        case .itemsGet:
            let params = try JSONDecoder().decode(ItemsGetParams.self, from: data)
            guard let item = items.first(where: { $0.id == params.itemID }) else {
                throw ProtocolError(code: .notFound, message: "synthetic item missing")
            }
            result = ItemsGetResult(item: item)
        case .itemsArtifactPath:
            let params = try JSONDecoder().decode(ItemsArtifactPathParams.self, from: data)
            guard let path = paths[params.artifactID] else { throw ProtocolError(code: .notFound, message: "synthetic file missing") }
            result = ItemsArtifactPathResult(path: path, openPolicy: .preview)
        case .researchList:
            let params = try JSONDecoder().decode(ResearchListParams.self, from: data)
            guard params.candidateID != nil, let candidate else { throw ProtocolError(code: .notFound, message: "synthetic candidate missing") }
            result = ResearchListResult(candidate: candidate, totalCount: 1, truncated: false)
        default:
            throw RPCChannelError.cancelled
        }
        return try JSONDecoder().decode(R.self, from: JSONEncoder().encode(result))
    }
}

/// 只允许读取 harness 输出目录里的合成文件；打开、访达和外部应用一律不调用。
@MainActor
final class UISnapshotHarnessSystem: PopoverPreferenceStore, ResumeSystem, ArtifactSystem {
    let readableRoot: URL
    init(readableRoot: URL) { self.readableRoot = readableRoot }

    func bool(forKey key: String) -> Bool? { nil }
    func set(_ value: Bool, forKey key: String) {}
    func directoryExists(_ path: String) -> Bool { false }
    func writeCommandFile(_ contents: String) throws -> URL { throw CocoaError(.fileWriteUnknown) }
    func openInTerminal(_ file: URL) throws {}
    func scheduleRemoval(_ file: URL, after seconds: TimeInterval) {}
    func open(_ url: URL) {}
    func isReadable(_ file: URL) -> Bool { file.path.hasPrefix(readableRoot.path) }
    func requiresReveal(_ file: URL) -> Bool { false }
    func openWithDefaultApp(_ file: URL) {}
    func revealInFinder(_ file: URL) {}
}
