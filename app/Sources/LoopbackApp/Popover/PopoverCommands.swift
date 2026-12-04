import Foundation
import LoopbackClient

/// Sends one UI command (SPEC §6.5.4). The live implementation wraps `LoopbackAppClient.request`;
/// tests substitute a fake so no service is needed.
protocol PopoverCommandSending: Sendable {
    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R
}

/// §18.12: commands go through the App's existing connection.
struct LiveCommandSender: PopoverCommandSending {
    let client: LoopbackAppClient

    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        try await client.request(method, params: params, as: R.self)
    }
}

/// Issues mutations with a `request_id` (SPEC §5.6) and retries only when the outcome is unknown
/// (the connection dropped or was not up). A retry re-sends byte-identical params, so the
/// `request_id` never changes between attempts of one command; a new user attempt builds new params.
struct PopoverCommandRunner: Sendable {
    let sender: any PopoverCommandSending
    /// Delays before attempt 2, 3, … (empty disables retries).
    var retryDelays: [Duration] = [.milliseconds(300), .seconds(1)]
    var makeRequestID: @Sendable () -> String = { "app-" + UUID().uuidString.lowercased() }

    func newRequestID() -> String { makeRequestID() }

    func run<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        var attempt = 0
        while true {
            try Task.checkCancellation()
            do {
                return try await sender.send(method, params: params, as: R.self)
            } catch {
                guard method != .itemsReplySource, Self.outcomeUnknown(error), attempt < retryDelays.count else { throw error }
                let delay = retryDelays[attempt]
                attempt += 1
                if delay > .zero { try await Task.sleep(for: delay) }
            }
        }
    }

    /// The request may or may not have reached the service: safe to replay with the same request_id.
    static func outcomeUnknown(_ error: any Error) -> Bool {
        if let channel = error as? RPCChannelError { return channel == .connectionClosed || channel == .timedOut }
        guard let error = error as? LoopbackClientError else { return false }
        switch error {
        case .transport, .notConnected: return true
        case .channel(let channel): return channel == .connectionClosed || channel == .timedOut
        default: return false
        }
    }
}

/// Maps a failed command to the toast text (SPEC §11.8, §6.8). Undo failures use §11.8 wording;
/// other conflicts reuse it (the SPEC has no separate text, see amendment request P18-1).
enum PopoverErrorText {
    static func protocolError(_ error: any Error) -> ProtocolError? {
        if let error = error as? ProtocolError { return error }
        if case .protocolError(let inner) = error as? LoopbackClientError { return inner }
        return nil
    }

    static func code(_ error: any Error) -> ErrorCode? { protocolError(error)?.code }

    static func text(for error: any Error) -> String {
        if let error = protocolError(error) {
            switch error.code {
            case .undoConflict: return "无法撤销：事项刚刚有了新变化"
            case .undoExpired: return "已超过撤销时间"
            case .versionConflict: return "操作未完成：事项刚刚有了新变化"
            case .invalidState: return "操作未完成：事项的状态已经变了"
            case .notFound: return "操作未完成：事项已不存在"
            case .sourceUnavailable: return "飞书未连接，暂时无法回复"
            case .storageUnavailable: return "回环服务处于降级模式"
            default: return "操作未完成：\(error.message)"
            }
        }
        if let error = error as? LoopbackClientError { return error.message }
        return "操作未完成"
    }

    /// Why one file of 「成果预览」 cannot be opened (§11.4「成果文件缺失」, §17.5). Shown inline
    /// next to the file instead of a toast: the row must say what is wrong, not just go quiet.
    /// The service answers `NOT_FOUND` for a missing, unattached or unreadable file, with the reason in `message`.
    static func artifactUnavailable(_ error: any Error) -> String {
        if let error = protocolError(error) {
            switch error.code {
            case .notFound: return error.message.isEmpty ? "成果文件不可用" : error.message
            case .storageUnavailable: return "回环服务处于降级模式，暂时无法打开成果"
            default: break
            }
        }
        return "无法访问成果文件：\(text(for: error))"
    }

    /// The service gave a path but the file is not there (moved, deleted) or this user cannot read it.
    static let artifactUnreadable = "无法读取成果文件：文件缺失或没有访问权限"
}
