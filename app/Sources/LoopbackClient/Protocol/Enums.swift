// Code shape mirrors server/internal/protocol (Go, source of truth). Keep in sync with the goldens
// under server/testdata/protocol; GoldenTests fails on any drift.

import Foundation

/// SPEC §6.4 Kind (§4.1.1)
public enum ItemKind: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case task = "task"
    case `self` = "self"
    case wait = "wait"
    case alert = "alert"
}

/// SPEC §6.4 State (§5.1)
public enum ItemState: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case pending = "pending"
    case inProgress = "in_progress"
    case waitingInput = "waiting_input"
    case awaitingReview = "awaiting_review"
    case todo = "todo"
    case alertOpen = "alert_open"
    case snoozed = "snoozed"
    case waitingOn = "waiting_on"
    case done = "done"
    case resolved = "resolved"
}

/// SPEC §6.4 Group (§5.2)
public enum ItemGroup: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case need = "need"
    case pending = "pending"
    case running = "running"
    case later = "later"
    case done = "done"
    case hidden = "hidden"
}

/// SPEC §6.4 Trust (§4.1.1 origin.trust)
public enum Trust: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case owner = "owner"
    case thirdParty = "third_party"
    case agent = "agent"
}

/// SPEC §6.4 ContentTrust (§4.1.1 origin.content_trust)
public enum ContentTrust: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case owner = "owner"
    case thirdParty = "third_party"
}

/// SPEC §6.4 SourceType (§4.1.1, §4.1.9). Default decoding is strict; the App opts into lenient unknown-value retention.
public struct SourceType: RawRepresentable, Codable, Sendable, Equatable, Hashable {
    public var rawValue: String
    public init(rawValue: String) { self.rawValue = rawValue }
    public static let manual = SourceType(rawValue: "manual")
    public static let cli = SourceType(rawValue: "cli")
    public static let feishu = SourceType(rawValue: "feishu")
    public static let agent = SourceType(rawValue: "agent")
    public static let folo = SourceType(rawValue: "folo")
    public var isKnown: Bool { [.manual, .cli, .feishu, .agent, .folo].contains(self) }
    public init(from decoder: any Decoder) throws {
        let rawValue = try decoder.singleValueContainer().decode(String.self)
        self.init(rawValue: rawValue)
        try LoopbackDecoder.checkKnown(isKnown, rawValue: rawValue, decoder: decoder)
    }
    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(rawValue)
    }
}

/// SPEC §6.4 SnoozeOption (§5.5)
public enum SnoozeOption: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case tenMinutes = "10m"
    case oneHour = "1h"
    case tonight = "tonight"
    case tomorrow = "tomorrow"
}

/// SPEC §6.4 AlertCode (§9.6)
public enum AlertCode: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case sourceAuth = "SOURCE_AUTH"
    case sourceError = "SOURCE_ERROR"
    case clientApproval = "CLIENT_APPROVAL"
}

/// SPEC §6.4 Step.status (§4.1.2)
public enum StepStatus: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case todo = "todo"
    case doing = "doing"
    case done = "done"
}

/// SPEC §6.4 ArtifactMeta.open_policy (§13.3)
public enum OpenPolicy: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case preview = "preview"
    case revealOnly = "reveal_only"
}

/// SPEC §6.4 Resume.template (§8.3)
public enum ResumeTemplate: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case cindy = "cindy"
    case claudeCode = "claude-code"
    case codex = "codex"
}

/// SPEC §6.4 ItemView.close_reason (§4.1.1)
public enum CloseReason: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case accepted = "accepted"
    case dismissed = "dismissed"
}

/// SPEC §6.4 ClientView.kind (§4.1.8)
public enum ClientKind: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case agent = "agent"
    case source = "source"
}

/// SPEC §6.4 ClientView.state (§4.1.8)
public enum ClientState: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case pending = "pending"
    case approved = "approved"
    case rejected = "rejected"
    case removed = "removed"
    case expired = "expired"
}

/// SPEC §4.1.9 SourceStatus (on the wire SourceView.status is a plain string)
public enum SourceStatus: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case ok = "ok"
    case paused = "paused"
    case disconnected = "disconnected"
    case authFailed = "auth_failed"
    case secretUnavailable = "secret_unavailable"
    case error = "error"
    case unconfigured = "unconfigured"
    case removed = "removed"
}

/// SPEC §6.4 ServiceView.mode (§16 F8)
public enum ServiceMode: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case normal = "normal"
    case degraded = "degraded"
}

/// SPEC §4.1.6 LeaseEndReason (also TASK_NOT_HELD details.reason, §5.9)
public enum LeaseEndReason: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case submitted = "submitted"
    case released = "released"
    case userReleased = "user_released"
    case dismissed = "dismissed"
    case takenOver = "taken_over"
    case clientRemoved = "client_removed"
    case reissued = "reissued"
    case unknownLease = "unknown_lease"
}

/// SPEC §6.4–6.5 UntrustedField. Default decoding is strict; the App opts into lenient unknown-value retention.
public struct UntrustedField: RawRepresentable, Codable, Sendable, Equatable, Hashable {
    public var rawValue: String
    public init(rawValue: String) { self.rawValue = rawValue }
    public static let title = UntrustedField(rawValue: "title")
    public static let summary = UntrustedField(rawValue: "summary")
    public static let originSenderLabel = UntrustedField(rawValue: "origin.sender_label")
    public static let researchSources = UntrustedField(rawValue: "research.sources")
    public var isKnown: Bool { [.title, .summary, .originSenderLabel, .researchSources].contains(self) }
    public init(from decoder: any Decoder) throws {
        let rawValue = try decoder.singleValueContainer().decode(String.self)
        self.init(rawValue: rawValue)
        try LoopbackDecoder.checkKnown(isKnown, rawValue: rawValue, decoder: decoder)
    }
    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(rawValue)
    }
}

/// SPEC §6.4 TimelineType
public enum TimelineType: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case itemCreated = "item.created"
    case itemQueued = "item.queued"
    case itemAssigned = "item.assigned"
    case itemUnassigned = "item.unassigned"
    case itemTakenOver = "item.taken_over"
    case taskClaimed = "task.claimed"
    case taskTakenOver = "task.taken_over"
    case taskTracked = "task.tracked"
    case taskPlanSet = "task.plan_set"
    case taskStepDone = "task.step_done"
    case taskUpdated = "task.updated"
    case taskAsked = "task.asked"
    case taskAnswered = "task.answered"
    case taskSubmitted = "task.submitted"
    case itemAwaitingReview = "item.awaiting_review"
    case taskReleasedByAgent = "task.released_by_agent"
    case taskReleasedByUser = "task.released_by_user"
    case itemAccepted = "item.accepted"
    case itemRejected = "item.rejected"
    case itemSnoozed = "item.snoozed"
    case itemWoken = "item.woken"
    case itemReopened = "item.reopened"
    case itemDismissed = "item.dismissed"
    case taskHolderRemoved = "task.holder_removed"
    case alertRaised = "alert.raised"
    case alertResolved = "alert.resolved"
    case itemReplySent = "item.reply_sent"
}

/// SPEC §6.4 Notify.category (§12.2; on the wire a plain string)
public enum NotifyCategory: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case review = "review"
    case input = "input"
    case blocked = "blocked"
    case waitReply = "wait_reply"
    case snoozeDue = "snooze_due"
    case approval = "approval"
    case remind24 = "remind24"
    case summary = "summary"
}

/// SPEC §6.5.1 tasks.wait reason
public enum WaitReason: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case claimable = "claimable"
    case rework = "rework"
    case answered = "answered"
    case rejected = "rejected"
    case accepted = "accepted"
    case userReleased = "user_released"
    case dismissed = "dismissed"
    case takenOver = "taken_over"
    case clientRemoved = "client_removed"
    case restored = "restored"
    case timeout = "timeout"
}

/// SPEC §6.5.1 tasks.list scope
public enum TaskScope: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case claimable = "claimable"
    case mine = "mine"
    case all = "all"
}

/// SPEC §6.5.4 items.create assign_to.kind
public enum AssignToKind: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case `self` = "self"
    case agent = "agent"
    case pool = "pool"
}

/// SPEC §6.8 ErrorCode
public enum ErrorCode: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case badRequest = "BAD_REQUEST"
    case payloadTooLarge = "PAYLOAD_TOO_LARGE"
    case unsupportedVersion = "UNSUPPORTED_VERSION"
    case methodNotFound = "METHOD_NOT_FOUND"
    case unauthenticated = "UNAUTHENTICATED"
    case forbidden = "FORBIDDEN"
    case clientPendingApproval = "CLIENT_PENDING_APPROVAL"
    case clientRejected = "CLIENT_REJECTED"
    case clientNameTaken = "CLIENT_NAME_TAKEN"
    case notFound = "NOT_FOUND"
    case invalidState = "INVALID_STATE"
    case taskNotClaimable = "TASK_NOT_CLAIMABLE"
    case taskAlreadyClaimed = "TASK_ALREADY_CLAIMED"
    case notEligible = "NOT_ELIGIBLE"
    case noTaskAvailable = "NO_TASK_AVAILABLE"
    case taskNotHeld = "TASK_NOT_HELD"
    case servicePaused = "SERVICE_PAUSED"
    case sourcePaused = "SOURCE_PAUSED"
    case ruleDisabled = "RULE_DISABLED"
    case versionConflict = "VERSION_CONFLICT"
    case undoExpired = "UNDO_EXPIRED"
    case undoConflict = "UNDO_CONFLICT"
    case artifactInvalid = "ARTIFACT_INVALID"
    case artifactTooLarge = "ARTIFACT_TOO_LARGE"
    case quotaExceeded = "QUOTA_EXCEEDED"
    case sourceUnavailable = "SOURCE_UNAVAILABLE"
    case sendFailed = "SEND_FAILED"
    case sendOutcomeUnknown = "SEND_OUTCOME_UNKNOWN"
    case rateLimited = "RATE_LIMITED"
    case storageFull = "STORAGE_FULL"
    case storageUnavailable = "STORAGE_UNAVAILABLE"
    case `internal` = "INTERNAL"
}

/// SPEC §6.6 event names
public enum EventName: String, Codable, Sendable, Equatable, Hashable, CaseIterable {
    case snapshotBegin = "snapshot.begin"
    case snapshotItems = "snapshot.items"
    case snapshotMeta = "snapshot.meta"
    case snapshotEnd = "snapshot.end"
    case itemUpserted = "item.upserted"
    case itemRemoved = "item.removed"
    case clientUpserted = "client.upserted"
    case clientRemoved = "client.removed"
    case sourceUpserted = "source.upserted"
    case routesChanged = "routes.changed"
    case serviceChanged = "service.changed"
    case settingsChanged = "settings.changed"
    case logAppended = "log.appended"
    case countsChanged = "counts.changed"
    case notify = "notify"
    case researchChanged = "research.changed"
}

/// SPEC §6.4–6.5 ClientView field domain.
public enum ClientViewState: String, Codable, Sendable, Equatable, CaseIterable {
    case pending = "pending"
    case approved = "approved"
    case rejected = "rejected"
    case expired = "expired"
}

/// SPEC §6.4–6.5 SourceView field domain. Closed by default; App decoding may retain unknown values as a secondary defense.
public struct SourceViewType: RawRepresentable, Codable, Sendable, Equatable, Hashable {
    public var rawValue: String
    public init(rawValue: String) { self.rawValue = rawValue }
    public static let manual = SourceViewType(rawValue: "manual")
    public static let cli = SourceViewType(rawValue: "cli")
    public static let feishu = SourceViewType(rawValue: "feishu")
    public static let folo = SourceViewType(rawValue: "folo")
    public var isKnown: Bool { [.manual, .cli, .feishu, .folo].contains(self) }
    public init(from decoder: any Decoder) throws {
        let rawValue = try decoder.singleValueContainer().decode(String.self)
        self.init(rawValue: rawValue)
        try LoopbackDecoder.checkKnown(isKnown, rawValue: rawValue, decoder: decoder)
    }
    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(rawValue)
    }
}

/// SPEC §6.4–6.5 SourcesReportParams field domain.
public enum ReportStatus: String, Codable, Sendable, Equatable, CaseIterable {
    case ok = "ok"
    case authFailed = "auth_failed"
    case error = "error"
}

/// SPEC §6.4–6.5 ItemsPushParams field domain.
public enum PushKind: String, Codable, Sendable, Equatable, CaseIterable {
    case task = "task"
    case selfItem = "self"
    case wait = "wait"
}
