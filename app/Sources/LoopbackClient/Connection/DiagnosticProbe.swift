import Foundation

/// The `hello` result as answered by the degraded diagnostic socket (AM-003). Unlike the normal
/// `hello`, `instance_id` may be `null` when the service could not open its database (§16 F8,
/// AM-002 P00-02), so the Swift `HelloResult` (which keeps it non-optional) cannot decode it.
struct DiagnosticHelloResult: Codable, Sendable, Equatable {
    var serverVersion: String
    var protocolRange: ProtocolRange
    var service: HelloService
    var instanceID: String?

    enum CodingKeys: String, CodingKey {
        case serverVersion = "server_version"
        case protocolRange = "protocol"
        case service
        case instanceID = "instance_id"
    }
}

/// What the diagnostic socket said (AM-003).
public struct DiagnosticReport: Sendable, Equatable {
    public var serverVersion: String
    public var status: StatusResult
    /// `status.degraded_reason`, shown by the connection banner (§16 F8).
    public var reason: String?
}

/// The AM-003 degraded-mode probe. When the configured socket cannot be connected, the App connects
/// to `/tmp/loopback-<uid>-diag/d.sock`, verifies the server uid, and runs exactly `hello` + `status`.
/// It never subscribes and never sends anything else.
public enum DiagnosticProbe {
    public static func probe(options: LoopbackConnectionOptions) async throws(LoopbackClientError) -> DiagnosticReport {
        let transport: SocketTransport
        do {
            transport = try SocketTransport.connect(path: options.paths.diagnosticSocketPath)
        } catch {
            throw LoopbackClientError.transport(error)
        }

        // AM-003: the diagnostic socket is verified exactly like the configured one (§6.1).
        let expected = options.expectedServerUID ?? geteuid()
        guard transport.peerUID == expected else {
            transport.shutdown()
            throw LoopbackClientError.serverIdentityMismatch(
                serverUID: transport.peerUID,
                expectedUID: expected
            )
        }

        let channel = RPCChannel(transport: transport, maxLineBytes: options.maxLineBytes)
        channel.start(onEvent: { _ in })
        defer { channel.close() }

        do {
            let hello = try await channel.call(
                .hello,
                params: HelloParams(client: HelloClient(kind: options.clientKind, version: options.clientVersion)),
                token: nil,
                as: DiagnosticHelloResult.self
            )
            guard hello.protocolRange.min <= protocolVersion, protocolVersion <= hello.protocolRange.max else {
                throw LoopbackClientError.versionMismatch(
                    serverVersion: hello.serverVersion,
                    range: hello.protocolRange
                )
            }
            let status = try await channel.call(
                .status,
                params: EmptyParams(),
                token: nil,
                as: StatusResult.self
            )
            return DiagnosticReport(
                serverVersion: hello.serverVersion,
                status: status,
                reason: status.degradedReason
            )
        } catch let error as LoopbackClientError {
            throw error
        } catch let error as ProtocolError {
            if error.code == .unsupportedVersion {
                throw LoopbackClientError.versionMismatch(serverVersion: nil, range: nil)
            }
            throw LoopbackClientError.protocolError(error)
        } catch let error as RPCChannelError {
            throw LoopbackClientError.channel(error)
        } catch let error as SocketTransportError {
            throw LoopbackClientError.transport(error)
        } catch {
            throw LoopbackClientError.channel(.connectionClosed)
        }
    }
}
