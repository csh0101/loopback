import Foundation

extension ErrorCode {
    /// SPEC §6.8 `retryable` column.
    public var retryable: Bool {
        switch self {
        case .clientPendingApproval, .servicePaused, .sourcePaused, .quotaExceeded,
             .sourceUnavailable, .rateLimited, .storageFull:
            true
        default:
            false
        }
    }

    /// SPEC §7.3 loopbackctl exit code for this error (10 for anything not listed).
    public var exitCode: Int {
        switch self {
        case .badRequest:
            1
        case .unauthenticated, .clientPendingApproval, .clientRejected, .clientNameTaken, .forbidden:
            3
        case .invalidState, .taskNotClaimable, .taskAlreadyClaimed, .notEligible, .taskNotHeld,
             .ruleDisabled, .versionConflict:
            4
        case .servicePaused, .sourcePaused, .rateLimited, .quotaExceeded, .storageFull:
            5
        case .notFound:
            6
        case .noTaskAvailable:
            7
        default:
            10
        }
    }
}

/// SPEC §6.2 / §6.8 `error` object of a failed response. Clients branch on `code`, never on `message`.
public struct ProtocolError: Codable, Sendable, Equatable, Error {
    public var code: ErrorCode
    public var message: String
    public var retryable: Bool
    @Omittable public var details: JSONObject?

    public init(code: ErrorCode, message: String, retryable: Bool? = nil, details: JSONObject? = nil) {
        self.code = code
        self.message = message
        self.retryable = retryable ?? code.retryable
        self.details = details
    }

    /// Well-known `details` keys (SPEC §6.8).
    public enum DetailKey {
        public static let field = "field"
        public static let state = "state"
        public static let reason = "reason"
        public static let hint = "hint"
        public static let providerCode = "provider_code"
        public static let retryAfterMS = "retry_after_ms"
    }

    /// `details.reason` of TASK_NOT_HELD as a LeaseEndReason (SPEC §5.9).
    public var leaseEndReason: LeaseEndReason? {
        details?[DetailKey.reason]?.stringValue.flatMap(LeaseEndReason.init(rawValue:))
    }
}
