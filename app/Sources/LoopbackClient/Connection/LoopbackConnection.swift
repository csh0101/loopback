import Darwin
import Foundation

/// Everything that can stop the App from talking to `loopbackd` (SPEC §6.1, §6.9, §11.2, §16).
public enum LoopbackClientError: Error, Equatable, Sendable {
    /// The server's uid is not ours: "回环服务身份异常" (§6.1).
    case serverIdentityMismatch(serverUID: UInt32, expectedUID: UInt32)
    case tokenUnavailable(path: String)
    case versionMismatch(serverVersion: String?, range: ProtocolRange?)
    case transport(SocketTransportError)
    case channel(RPCChannelError)
    case path(LoopbackPathError)
    case protocolError(ProtocolError)
    case authenticationFailed
    case degraded(String?)
    case notConnected

    /// Chinese banner text for the App (§11.2, §16 F8/F17).
    public var message: String {
        switch self {
        case .serverIdentityMismatch:
            "回环服务身份异常，已断开连接"
        case .tokenUnavailable(let path):
            "无法读取身份凭据（\(path)），请重启回环"
        case .versionMismatch:
            "服务版本不匹配，请重启回环服务"
        case .transport(.connectFailed):
            "本地任务服务未运行"
        case .transport:
            "与本地任务服务的连接已断开"
        case .channel(.lineTooLong):
            "收到超过上限的消息，已断开连接"
        case .channel:
            "与本地任务服务的连接已断开"
        case .path(let error):
            error.message
        case .protocolError(let error):
            error.message
        case .authenticationFailed:
            "无法验证身份，请重启回环"
        case .degraded(let reason):
            reason ?? "服务处于降级模式"
        case .notConnected:
            "本地任务服务未运行"
        }
    }

    /// True when the failure means "the service is not there", as opposed to a protocol fault.
    public var isServiceNotRunning: Bool {
        switch self {
        case .transport(let error):
            error.isServiceNotRunning
        case .notConnected:
            true
        default:
            false
        }
    }

    /// True when `connect(2)` failed because nothing is listening at the configured socket
    /// (`ENOENT`/`ECONNREFUSED`): the only case that triggers the AM-003 diagnostic socket.
    public var isConnectMissing: Bool {
        if case .transport(.connectFailed(_, let code)) = self {
            return code == ENOENT || code == ECONNREFUSED
        }
        return false
    }

    public var isVersionMismatch: Bool {
        if case .versionMismatch = self { return true }
        if case .protocolError(let error) = self, error.code == .unsupportedVersion { return true }
        return false
    }
}

extension LoopbackClientError: LocalizedError {
    public var errorDescription: String? { message }
}

/// How to reach the service and how to introduce ourselves (SPEC §6.1, §6.5.5, §18.12).
public struct LoopbackConnectionOptions: Sendable {
    public var paths: LoopbackPaths
    /// Sent in `hello.client.version` (§6.5.5).
    public var clientVersion: String
    /// `hello.client.kind`: `app` for Loopback.app (§6.5.5, AM-002 P00-07).
    public var clientKind: String
    /// The uid the server must run as. Defaults to our own effective uid (§6.1).
    public var expectedServerUID: UInt32?
    /// `rpc.max_line_bytes` (§14.1).
    public let maxLineBytes = 1_048_576

    public init(
        paths: LoopbackPaths,
        clientVersion: String,
        clientKind: String = "app",
        expectedServerUID: UInt32? = nil
    ) {
        self.paths = paths
        self.clientVersion = clientVersion
        self.clientKind = clientKind
        self.expectedServerUID = expectedServerUID
    }

    func withExpectedServerUID(_ uid: UInt32?) -> LoopbackConnectionOptions {
        var copy = self
        copy.expectedServerUID = uid
        return copy
    }
}

/// A connected, identity-checked, hello-negotiated connection (SPEC §18.12 steps 1–2).
public final class LoopbackConnection: @unchecked Sendable {
    public let channel: RPCChannel
    public let helloResult: HelloResult
    private let tokenLock = NSLock()
    private var currentToken: String
    private let tokenPath: String
    public var token: String { tokenLock.withLock { currentToken } }
    /// True when `hello` reported a protocol range that contains our version (§6.9).
    public var isCompatible: Bool {
        helloResult.protocolRange.min <= protocolVersion && protocolVersion <= helloResult.protocolRange.max
    }

    private init(channel: RPCChannel, helloResult: HelloResult, token: String, tokenPath: String) {
        self.channel = channel
        self.helloResult = helloResult
        self.currentToken = token
        self.tokenPath = tokenPath
    }

    /// Connects, verifies the peer uid, reads `ui.token`, and runs `hello` (SPEC §6.1, §18.12).
    ///
    /// - Parameters:
    ///   - onEvent: receives event envelopes (only subscription connections get them).
    ///   - onClose: called once when the connection ends.
    public static func connect(
        options: LoopbackConnectionOptions,
        onEvent: (@Sendable (EventEnvelope) -> Void)? = nil,
        onClose: (@Sendable ((any Error)?) -> Void)? = nil
    ) async throws -> LoopbackConnection {
        if options.paths.socketFallback {
            let dir = (options.paths.socketPath as NSString).deletingLastPathComponent
            do { try LoopbackPathResolver(environment: .current()).checkSocketDir(dir) }
            catch { throw LoopbackClientError.path(error) }
        }
        let transport: SocketTransport
        do {
            transport = try SocketTransport.connect(path: options.paths.socketPath)
        } catch {
            throw LoopbackClientError.transport(error)
        }

        // SPEC §6.1: the client must confirm the server runs as the same user, else disconnect and
        // report "回环服务身份异常".
        let expected = options.expectedServerUID ?? geteuid()
        guard transport.peerUID == expected else {
            transport.shutdown()
            throw LoopbackClientError.serverIdentityMismatch(
                serverUID: transport.peerUID,
                expectedUID: expected
            )
        }

        var token = try? readToken(path: options.paths.uiTokenPath)
        let channel = RPCChannel(transport: transport, maxLineBytes: options.maxLineBytes)
        channel.start(onEvent: onEvent ?? { _ in }, onClose: onClose)

        do {
            let params = HelloParams(client: HelloClient(kind: options.clientKind, version: options.clientVersion,
                                                           features: [featureResearch]))
            let hello: HelloResult
            do {
                hello = try await channel.call(.hello, params: params, token: token, as: HelloResult.self)
            } catch let error as ProtocolError where error.code == .unauthenticated {
                token = try readToken(path: options.paths.uiTokenPath)
                hello = try await channel.call(.hello, params: params, token: token, as: HelloResult.self)
            }
            guard hello.protocolRange.min <= protocolVersion, protocolVersion <= hello.protocolRange.max else {
                channel.close()
                throw LoopbackClientError.versionMismatch(
                    serverVersion: hello.serverVersion,
                    range: hello.protocolRange
                )
            }
            if hello.service.mode == .degraded {
                let status = try await channel.call(.status, params: EmptyParams(), token: nil, as: StatusResult.self)
                throw LoopbackClientError.degraded(status.degradedReason)
            }
            guard let token else { throw LoopbackClientError.tokenUnavailable(path: options.paths.uiTokenPath) }
            return LoopbackConnection(channel: channel, helloResult: hello, token: token, tokenPath: options.paths.uiTokenPath)
        } catch let error as LoopbackClientError {
            channel.close()
            throw error
        } catch let error as ProtocolError {
            channel.close()
            if error.code == .unauthenticated { throw LoopbackClientError.authenticationFailed }
            if error.code == .unsupportedVersion {
                throw LoopbackClientError.versionMismatch(serverVersion: nil, range: nil)
            }
            throw LoopbackClientError.protocolError(error)
        } catch let error as RPCChannelError {
            channel.close()
            throw LoopbackClientError.channel(error)
        } catch {
            channel.close()
            throw LoopbackClientError.channel(.connectionClosed)
        }
    }

    /// Reads `paths.ui_token` (§6.3, §14.1). The file is created 0600 by the service on first start.
    public static func readToken(path: String) throws -> String {
        try readToken(path: path, expectedUID: getuid())
    }

    static func readToken(path: String, expectedUID: uid_t) throws -> String {
        let unavailable = LoopbackClientError.tokenUnavailable(path: path)
        guard !path.utf8.contains(0) else { throw unavailable }
        var fd: Int32
        repeat {
            fd = Darwin.open(path, O_RDONLY | O_NOFOLLOW | O_NONBLOCK | O_CLOEXEC)
        } while fd < 0 && errno == EINTR
        guard fd >= 0 else { throw unavailable }
        defer { Darwin.close(fd) }

        var info = stat()
        guard fstat(fd, &info) == 0,
              info.st_mode & S_IFMT == S_IFREG,
              info.st_uid == expectedUID,
              info.st_mode & 0o7777 == 0o600 else { throw unavailable }

        return try readTokenContents(fd: fd, observedSize: info.st_size, path: path)
    }

    static func readTokenContents(fd: Int32, observedSize: off_t, path: String) throws -> String {
        let unavailable = LoopbackClientError.tokenUnavailable(path: path)
        guard (1...4096).contains(observedSize) else { throw unavailable }
        let size = Int(observedSize)
        var bytes = [UInt8](repeating: 0, count: size)
        var offset = 0
        while offset < size {
            let count = bytes.withUnsafeMutableBytes { buffer in
                Darwin.read(fd, buffer.baseAddress!.advanced(by: offset), buffer.count - offset)
            }
            if count < 0 {
                if errno == EINTR { continue }
                throw unavailable
            }
            if count == 0 { throw unavailable }
            offset += count
        }
        // Detect growth on the same inode without reading beyond the original size.
        var finalInfo = stat()
        guard fstat(fd, &finalInfo) == 0, finalInfo.st_size == observedSize,
              let text = String(bytes: bytes, encoding: .utf8) else {
            throw unavailable
        }
        let token = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !token.isEmpty else { throw unavailable }
        return token
    }

    /// A token authenticates each envelope independently, including the subscription request.
    func call<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P?, as resultType: R.Type
    ) async throws -> R {
        do {
            return try await channel.call(method, params: params, token: token, as: R.self)
        } catch let error as ProtocolError where error.code == .unauthenticated {
            let fresh = try Self.readToken(path: tokenPath)
            tokenLock.withLock { currentToken = fresh }
            do { return try await channel.call(method, params: params, token: fresh, as: R.self) }
            catch let error as ProtocolError where error.code == .unauthenticated {
                throw LoopbackClientError.authenticationFailed
            }
        }
    }

    deinit { channel.close() }

    public func close() {
        channel.close()
    }
}
