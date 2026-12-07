// Code shape mirrors server/internal/protocol (Go, source of truth). Keep in sync with the goldens
// under server/testdata/protocol; GoldenTests fails on any drift.

import Foundation

/// SPEC §6.4 ClientRef
public struct ClientRef: Codable, Sendable, Equatable {
    public var id: String
    public var name: String
    public var displayName: String
    public var letter: String
    public var removed: Bool

    public init(
        id: String,
        name: String,
        displayName: String,
        letter: String,
        removed: Bool
    ) {
        self.id = id
        self.name = name
        self.displayName = displayName
        self.letter = letter
        self.removed = removed
    }

    enum CodingKeys: String, CodingKey {
        case id
        case name
        case displayName = "display_name"
        case letter
        case removed
    }
}

/// SPEC §6.4 OriginRef (Origin.ref, §4.1.1, §9.4.4)
public struct OriginRef: Codable, Sendable, Equatable {
    @Omittable public var chatID: String?
    @Omittable public var messageID: String?
    @Omittable public var rootID: String?
    @Omittable public var key: String?

    public init(
        chatID: String? = nil,
        messageID: String? = nil,
        rootID: String? = nil,
        key: String? = nil
    ) {
        self.chatID = chatID
        self.messageID = messageID
        self.rootID = rootID
        self.key = key
    }

    enum CodingKeys: String, CodingKey {
        case chatID = "chat_id"
        case messageID = "message_id"
        case rootID = "root_id"
        case key
    }
}

/// SPEC §6.4 Origin (§4.1.1)
public struct Origin: Codable, Sendable, Equatable {
    @Nullable public var sourceID: String?
    public var sourceType: SourceType
    public var channelLabel: String
    @Nullable public var senderLabel: String?
    @Nullable public var url: String?
    @Nullable public var ref: OriginRef?
    public var trust: Trust
    public var contentTrust: ContentTrust
    public var receivedAt: Time

    public init(
        sourceID: String? = nil,
        sourceType: SourceType,
        channelLabel: String,
        senderLabel: String? = nil,
        url: String? = nil,
        ref: OriginRef? = nil,
        trust: Trust,
        contentTrust: ContentTrust,
        receivedAt: Time
    ) {
        self.sourceID = sourceID
        self.sourceType = sourceType
        self.channelLabel = channelLabel
        self.senderLabel = senderLabel
        self.url = url
        self.ref = ref
        self.trust = trust
        self.contentTrust = contentTrust
        self.receivedAt = receivedAt
    }

    enum CodingKeys: String, CodingKey {
        case sourceID = "source_id"
        case sourceType = "source_type"
        case channelLabel = "channel_label"
        case senderLabel = "sender_label"
        case url
        case ref
        case trust
        case contentTrust = "content_trust"
        case receivedAt = "received_at"
    }
}

/// SPEC §6.4 Step (§4.1.2)
public struct Step: Codable, Sendable, Equatable {
    public var index: Int
    public var title: String
    public var status: StepStatus

    public init(
        index: Int,
        title: String,
        status: StepStatus
    ) {
        self.index = index
        self.title = title
        self.status = status
    }

    enum CodingKeys: String, CodingKey {
        case index
        case title
        case status
    }
}

/// SPEC §6.4 Exchange (§4.1.3)
public struct Exchange: Codable, Sendable, Equatable {
    public var round: Int
    public var seq: Int
    public var question: String
    public var choices: [String]
    public var askedAt: Time
    @Nullable public var answer: String?
    @Nullable public var answeredAt: Time?
    public var withdrawn: Bool

    public init(
        round: Int,
        seq: Int,
        question: String,
        choices: [String],
        askedAt: Time,
        answer: String? = nil,
        answeredAt: Time? = nil,
        withdrawn: Bool
    ) {
        self.round = round
        self.seq = seq
        self.question = question
        self.choices = choices
        self.askedAt = askedAt
        self.answer = answer
        self.answeredAt = answeredAt
        self.withdrawn = withdrawn
    }

    enum CodingKeys: String, CodingKey {
        case round
        case seq
        case question
        case choices
        case askedAt = "asked_at"
        case answer
        case answeredAt = "answered_at"
        case withdrawn
    }
}

/// SPEC §6.4 ArtifactMeta (§4.1.5)
public struct ArtifactMeta: Codable, Sendable, Equatable {
    public var id: String
    public var round: Int
    public var name: String
    public var size: Int
    public var sha256: String
    public var uti: String
    public var openPolicy: OpenPolicy
    public var missing: Bool

    public init(
        id: String,
        round: Int,
        name: String,
        size: Int,
        sha256: String,
        uti: String,
        openPolicy: OpenPolicy,
        missing: Bool
    ) {
        self.id = id
        self.round = round
        self.name = name
        self.size = size
        self.sha256 = sha256
        self.uti = uti
        self.openPolicy = openPolicy
        self.missing = missing
    }

    enum CodingKeys: String, CodingKey {
        case id
        case round
        case name
        case size
        case sha256
        case uti
        case openPolicy = "open_policy"
        case missing
    }
}

/// SPEC §6.4 Submission (§4.1.4)
public struct Submission: Codable, Sendable, Equatable {
    public var round: Int
    public var summary: String
    public var artifacts: [ArtifactMeta]
    public var submittedAt: Time
    public var by: ClientRef

    public init(
        round: Int,
        summary: String,
        artifacts: [ArtifactMeta],
        submittedAt: Time,
        by: ClientRef
    ) {
        self.round = round
        self.summary = summary
        self.artifacts = artifacts
        self.submittedAt = submittedAt
        self.by = by
    }

    enum CodingKeys: String, CodingKey {
        case round
        case summary
        case artifacts
        case submittedAt = "submitted_at"
        case by
    }
}

/// SPEC §6.4 Resume (§8.3)
public struct Resume: Codable, Sendable, Equatable {
    public var template: ResumeTemplate
    public var sessionID: String
    @Nullable public var cwd: String?

    public init(
        template: ResumeTemplate,
        sessionID: String,
        cwd: String? = nil
    ) {
        self.template = template
        self.sessionID = sessionID
        self.cwd = cwd
    }

    enum CodingKeys: String, CodingKey {
        case template
        case sessionID = "session_id"
        case cwd
    }
}

/// SPEC §6.4 TimelineEvent (§4.1.7); actor is `user`, `agent:<client_id>`, `source:<source_id>` or `system`
public struct TimelineEvent: Codable, Sendable, Equatable {
    public var seq: Int
    public var at: Time
    public var actor: String
    public var type: TimelineType
    public var text: String
    public var data: JSONObject

    public init(
        seq: Int,
        at: Time,
        actor: String,
        type: TimelineType,
        text: String,
        data: JSONObject
    ) {
        self.seq = seq
        self.at = at
        self.actor = actor
        self.type = type
        self.text = text
        self.data = data
    }

    public init(from decoder: any Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        seq = try fields.decode(Int.self, forKey: .seq)
        at = try fields.decode(Time.self, forKey: .at)
        actor = try fields.decode(String.self, forKey: .actor)
        type = try fields.decode(TimelineType.self, forKey: .type)
        text = try fields.decode(String.self, forKey: .text)
        data = try fields.decode(JSONObject.self, forKey: .data)
        for (key, value) in data {
            let valid: Bool
            switch key {
            case "reason", "by", "candidate_id": valid = value.stringValue != nil
            case "round": valid = value.doubleValue != nil
            case "favorites", "duplicates", "sources_used", "sources_omitted":
                if case .integer(let n) = value { valid = n >= 0 } else { valid = false }
            case "artifacts": valid = Self.validTimelineArtifacts(value)
            case "option": valid = value.stringValue.flatMap(SnoozeOption.init(rawValue:)) != nil
            default: valid = true
            }
            if !valid { throw DecodingError.dataCorruptedError(forKey: .data, in: fields, debugDescription: "invalid timeline field \(key)") }
        }
    }

    private static func validTimelineArtifacts(_ value: JSONValue) -> Bool {
        guard case .array(let artifacts) = value else { return false }
        for artifact in artifacts {
            guard case .object(let fields) = artifact,
                  case .string = fields["id"],
                  case .string = fields["sha256"] else { return false }
        }
        return true
    }

    enum CodingKeys: String, CodingKey {
        case seq
        case at
        case actor
        case type
        case text
        case data
    }
}

/// SPEC §6.4 SnoozeView (ItemView.snooze)
public struct SnoozeView: Codable, Sendable, Equatable {
    @Nullable public var until: Time?
    @Nullable public var option: SnoozeOption?
    public var label: String
    public var resumeState: ItemState

    public init(
        until: Time? = nil,
        option: SnoozeOption? = nil,
        label: String,
        resumeState: ItemState
    ) {
        self.until = until
        self.option = option
        self.label = label
        self.resumeState = resumeState
    }

    enum CodingKeys: String, CodingKey {
        case until
        case option
        case label
        case resumeState = "resume_state"
    }
}

/// SPEC §6.4 AlertView (ItemView.alert, §9.6)
public struct AlertView: Codable, Sendable, Equatable {
    public var code: AlertCode
    public var subjectID: String
    public var message: String
    public var affected: [String]

    public init(
        code: AlertCode,
        subjectID: String,
        message: String,
        affected: [String]
    ) {
        self.code = code
        self.subjectID = subjectID
        self.message = message
        self.affected = affected
    }

    enum CodingKeys: String, CodingKey {
        case code
        case subjectID = "subject_id"
        case message
        case affected
    }
}

/// SPEC §6.4 ItemView; `timeline` is only present in items.get
public struct ItemView: Codable, Sendable, Equatable {
    public var id: ItemID
    public var kind: ItemKind
    public var state: ItemState
    public var group: ItemGroup
    public var title: String
    public var summary: String
    public var origin: Origin
    @Nullable public var assignee: ClientRef?
    @Nullable public var holder: ClientRef?
    @Nullable public var executor: ClientRef?
    public var round: Int
    public var plan: [Step]
    public var progressText: String
    @Nullable public var progressAt: Time?
    public var progressRev: Int
    @Nullable public var question: Exchange?
    @Nullable public var reworkFeedback: String?
    public var submissions: [Submission]
    @Nullable public var resume: Resume?
    @Nullable public var snooze: SnoozeView?
    @Nullable public var waitOnLabel: String?
    @Nullable public var alert: AlertView?
    public var tracked: Bool
    @Nullable public var eligibilityLabel: String?
    @Nullable public var closeReason: CloseReason?
    public var createdAt: Time
    public var updatedAt: Time
    public var stateEnteredAt: Time
    public var groupEnteredAt: Time
    @Nullable public var closedAt: Time?
    public var version: Int
    @Omittable public var timeline: [TimelineEvent]?
    @Omittable public var research: ResearchBriefView?

    public init(
        id: ItemID,
        kind: ItemKind,
        state: ItemState,
        group: ItemGroup,
        title: String,
        summary: String,
        origin: Origin,
        assignee: ClientRef? = nil,
        holder: ClientRef? = nil,
        executor: ClientRef? = nil,
        round: Int,
        plan: [Step],
        progressText: String,
        progressAt: Time? = nil,
        progressRev: Int,
        question: Exchange? = nil,
        reworkFeedback: String? = nil,
        submissions: [Submission],
        resume: Resume? = nil,
        snooze: SnoozeView? = nil,
        waitOnLabel: String? = nil,
        alert: AlertView? = nil,
        tracked: Bool,
        eligibilityLabel: String? = nil,
        closeReason: CloseReason? = nil,
        createdAt: Time,
        updatedAt: Time,
        stateEnteredAt: Time,
        groupEnteredAt: Time,
        closedAt: Time? = nil,
        version: Int,
        timeline: [TimelineEvent]? = nil,
        research: ResearchBriefView? = nil
    ) {
        self.id = id
        self.kind = kind
        self.state = state
        self.group = group
        self.title = title
        self.summary = summary
        self.origin = origin
        self.assignee = assignee
        self.holder = holder
        self.executor = executor
        self.round = round
        self.plan = plan
        self.progressText = progressText
        self.progressAt = progressAt
        self.progressRev = progressRev
        self.question = question
        self.reworkFeedback = reworkFeedback
        self.submissions = submissions
        self.resume = resume
        self.snooze = snooze
        self.waitOnLabel = waitOnLabel
        self.alert = alert
        self.tracked = tracked
        self.eligibilityLabel = eligibilityLabel
        self.closeReason = closeReason
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.stateEnteredAt = stateEnteredAt
        self.groupEnteredAt = groupEnteredAt
        self.closedAt = closedAt
        self.version = version
        self.timeline = timeline
        self.research = research
    }

    enum CodingKeys: String, CodingKey {
        case id
        case kind
        case state
        case group
        case title
        case summary
        case origin
        case assignee
        case holder
        case executor
        case round
        case plan
        case progressText = "progress_text"
        case progressAt = "progress_at"
        case progressRev = "progress_rev"
        case question
        case reworkFeedback = "rework_feedback"
        case submissions
        case resume
        case snooze
        case waitOnLabel = "wait_on_label"
        case alert
        case tracked
        case eligibilityLabel = "eligibility_label"
        case closeReason = "close_reason"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
        case stateEnteredAt = "state_entered_at"
        case groupEnteredAt = "group_entered_at"
        case closedAt = "closed_at"
        case version
        case timeline
        case research
    }
}

/// SPEC §6.4 TaskOrigin (TaskView.origin)
public struct TaskOrigin: Codable, Sendable, Equatable {
    public var sourceType: String
    public var channelLabel: String
    @Nullable public var senderLabel: String?
    @Nullable public var url: String?
    @Nullable public var ref: JSONObject?
    public var trust: Trust

    public init(
        sourceType: String,
        channelLabel: String,
        senderLabel: String? = nil,
        url: String? = nil,
        ref: JSONObject? = nil,
        trust: Trust
    ) {
        self.sourceType = sourceType
        self.channelLabel = channelLabel
        self.senderLabel = senderLabel
        self.url = url
        self.ref = ref
        self.trust = trust
    }

    enum CodingKeys: String, CodingKey {
        case sourceType = "source_type"
        case channelLabel = "channel_label"
        case senderLabel = "sender_label"
        case url
        case ref
        case trust
    }
}

/// SPEC §6.4 TaskView
public struct TaskView: Codable, Sendable, Equatable {
    public var id: ItemID
    public var state: ItemState
    public var round: Int
    public var title: String
    public var summary: String
    public var untrustedFields: [UntrustedField]
    public var origin: TaskOrigin
    @Nullable public var assignee: String?
    public var heldByMe: Bool
    public var plan: [Step]
    public var progressText: String
    public var exchanges: [Exchange]
    @Nullable public var reworkFeedback: String?
    @Nullable public var previousSubmission: Submission?
    public var createdAt: Time
    @Omittable public var research: ResearchBriefView?

    public init(
        id: ItemID,
        state: ItemState,
        round: Int,
        title: String,
        summary: String,
        untrustedFields: [UntrustedField],
        origin: TaskOrigin,
        assignee: String? = nil,
        heldByMe: Bool,
        plan: [Step],
        progressText: String,
        exchanges: [Exchange],
        reworkFeedback: String? = nil,
        previousSubmission: Submission? = nil,
        createdAt: Time,
        research: ResearchBriefView? = nil
    ) {
        self.id = id
        self.state = state
        self.round = round
        self.title = title
        self.summary = summary
        self.untrustedFields = untrustedFields
        self.origin = origin
        self.assignee = assignee
        self.heldByMe = heldByMe
        self.plan = plan
        self.progressText = progressText
        self.exchanges = exchanges
        self.reworkFeedback = reworkFeedback
        self.previousSubmission = previousSubmission
        self.createdAt = createdAt
        self.research = research
    }

    enum CodingKeys: String, CodingKey {
        case id
        case state
        case round
        case title
        case summary
        case untrustedFields = "untrusted_fields"
        case origin
        case assignee
        case heldByMe = "held_by_me"
        case plan
        case progressText = "progress_text"
        case exchanges
        case reworkFeedback = "rework_feedback"
        case previousSubmission = "previous_submission"
        case createdAt = "created_at"
        case research
    }
}

/// SPEC §6.4 ClientView (§4.1.8); `online` is null for CLI sources
public struct ClientView: Codable, Sendable, Equatable {
    public var id: String
    public var kind: ClientKind
    public var name: String
    public var displayName: String
    public var letter: String
    public var state: ClientViewState
    @Nullable public var online: Bool?
    @Nullable public var lastSeenAt: Time?
    public var heldCount: Int
    public var trackedOpenCount: Int
    public var createdAt: Time
    @Nullable public var approvedAt: Time?

    public init(
        id: String,
        kind: ClientKind,
        name: String,
        displayName: String,
        letter: String,
        state: ClientViewState,
        online: Bool? = nil,
        lastSeenAt: Time? = nil,
        heldCount: Int,
        trackedOpenCount: Int,
        createdAt: Time,
        approvedAt: Time? = nil
    ) {
        self.id = id
        self.kind = kind
        self.name = name
        self.displayName = displayName
        self.letter = letter
        self.state = state
        self.online = online
        self.lastSeenAt = lastSeenAt
        self.heldCount = heldCount
        self.trackedOpenCount = trackedOpenCount
        self.createdAt = createdAt
        self.approvedAt = approvedAt
    }

    enum CodingKeys: String, CodingKey {
        case id
        case kind
        case name
        case displayName = "display_name"
        case letter
        case state
        case online
        case lastSeenAt = "last_seen_at"
        case heldCount = "held_count"
        case trackedOpenCount = "tracked_open_count"
        case createdAt = "created_at"
        case approvedAt = "approved_at"
    }
}

/// SPEC §6.4 FeishuView (SourceView.feishu, only on src_feishu)
public struct FeishuView: Codable, Sendable, Equatable {
    @Nullable public var appID: String?
    public var secretSet: Bool
    @Nullable public var botName: String?
    @Nullable public var tenantName: String?
    @Nullable public var ownerLabel: String?
    public var pairingActive: Bool

    public init(
        appID: String? = nil,
        secretSet: Bool,
        botName: String? = nil,
        tenantName: String? = nil,
        ownerLabel: String? = nil,
        pairingActive: Bool
    ) {
        self.appID = appID
        self.secretSet = secretSet
        self.botName = botName
        self.tenantName = tenantName
        self.ownerLabel = ownerLabel
        self.pairingActive = pairingActive
    }

    enum CodingKeys: String, CodingKey {
        case appID = "app_id"
        case secretSet = "secret_set"
        case botName = "bot_name"
        case tenantName = "tenant_name"
        case ownerLabel = "owner_label"
        case pairingActive = "pairing_active"
    }
}

/// SPEC §6.4 SourceView (§4.1.9); `status` is a plain string on the wire, see `sourceStatus`
public struct SourceView: Codable, Sendable, Equatable {
    public var id: String
    public var type: SourceViewType
    public var displayName: String
    public var letter: String
    public var status: String
    public var statusMessage: String
    @Nullable public var lastEventAt: Time?
    public var routable: Bool
    public var config: JSONObject
    @Omittable public var feishu: FeishuView?

    public init(
        id: String,
        type: SourceViewType,
        displayName: String,
        letter: String,
        status: String,
        statusMessage: String,
        lastEventAt: Time? = nil,
        routable: Bool,
        config: JSONObject,
        feishu: FeishuView? = nil
    ) {
        self.id = id
        self.type = type
        self.displayName = displayName
        self.letter = letter
        self.status = status
        self.statusMessage = statusMessage
        self.lastEventAt = lastEventAt
        self.routable = routable
        self.config = config
        self.feishu = feishu
    }

    enum CodingKeys: String, CodingKey {
        case id
        case type
        case displayName = "display_name"
        case letter
        case status
        case statusMessage = "status_message"
        case lastEventAt = "last_event_at"
        case routable
        case config
        case feishu
    }

    /// `status` as a known SourceStatus, or nil for a value this client does not know.
    public var sourceStatus: SourceStatus? { SourceStatus(rawValue: status) }
}

/// SPEC §6.4 Counts (§5.2)
public struct Counts: Codable, Sendable, Equatable {
    public var need: Int
    public var pending: Int
    public var running: Int
    public var later: Int

    public init(
        need: Int,
        pending: Int,
        running: Int,
        later: Int
    ) {
        self.need = need
        self.pending = pending
        self.running = running
        self.later = later
    }

    enum CodingKeys: String, CodingKey {
        case need
        case pending
        case running
        case later
    }
}

/// SPEC §6.4 ServiceView
public struct ServiceView: Codable, Sendable, Equatable {
    public var accepting: Bool
    public var mode: ServiceMode
    @Nullable public var degradedReason: String?
    public var serverVersion: String

    public init(
        accepting: Bool,
        mode: ServiceMode,
        degradedReason: String? = nil,
        serverVersion: String
    ) {
        self.accepting = accepting
        self.mode = mode
        self.degradedReason = degradedReason
        self.serverVersion = serverVersion
    }

    enum CodingKeys: String, CodingKey {
        case accepting
        case mode
        case degradedReason = "degraded_reason"
        case serverVersion = "server_version"
    }
}

/// SPEC §6.4 LogLine (§15)
public struct LogLine: Codable, Sendable, Equatable {
    public var at: Time
    public var text: String

    public init(
        at: Time,
        text: String
    ) {
        self.at = at
        self.text = text
    }

    enum CodingKeys: String, CodingKey {
        case at
        case text
    }
}

/// SPEC §6.4 Notify (§12); `category` is a plain string on the wire, see `notifyCategory`
public struct Notify: Codable, Sendable, Equatable {
    public var id: String
    public var category: String
    @Nullable public var itemID: ItemID?
    public var title: String
    public var body: String

    public init(
        id: String,
        category: String,
        itemID: ItemID? = nil,
        title: String,
        body: String
    ) {
        self.id = id
        self.category = category
        self.itemID = itemID
        self.title = title
        self.body = body
    }

    enum CodingKeys: String, CodingKey {
        case id
        case category
        case itemID = "item_id"
        case title
        case body
    }

    /// `category` as a known NotifyCategory, or nil for a value this client does not know.
    public var notifyCategory: NotifyCategory? { NotifyCategory(rawValue: category) }
}

/// SPEC §4.1.10 Route (§6.6 routes)
public struct Route: Codable, Sendable, Equatable {
    public var sourceID: String
    public var clientID: String

    public init(
        sourceID: String,
        clientID: String
    ) {
        self.sourceID = sourceID
        self.clientID = clientID
    }

    enum CodingKeys: String, CodingKey {
        case sourceID = "source_id"
        case clientID = "client_id"
    }
}
