// Code shape mirrors server/internal/protocol/research.go (Go, source of truth).
// AM-041 / Folo research SPEC §4, §8. W0 freezes wire types only.

import Foundation

/// AM-041: the only research capability identifier.
public let featureResearch = "research"

/// SPEC §4.3: current items.research_json schema version.
public let researchSchemaVersion = 1

/// SPEC §5.6 / §8.3: the only research Skill identifier in v1.
public let researchSkillDeepMemo = "deep-research-memo"

/// SPEC §4.5: fixed built-in Folo source ID.
public let sourceIDFolo = "src_folo"

/// SPEC §4.2 ResearchSourceView. Nullable keys remain present on the wire.
public struct ResearchSourceView: Codable, Sendable, Equatable {
    public var key: String
    public var title: String
    @Nullable public var url: String?
    @Nullable public var authorLabel: String?
    @Nullable public var publishedAt: Time?
    public var favoritedAt: Time

    public init(
        key: String,
        title: String,
        url: String? = nil,
        authorLabel: String? = nil,
        publishedAt: Time? = nil,
        favoritedAt: Time
    ) {
        self.key = key
        self.title = title
        self.url = url
        self.authorLabel = authorLabel
        self.publishedAt = publishedAt
        self.favoritedAt = favoritedAt
    }

    enum CodingKeys: String, CodingKey {
        case key
        case title
        case url
        case authorLabel = "author_label"
        case publishedAt = "published_at"
        case favoritedAt = "favorited_at"
    }
}

/// SPEC §4.2 ResearchCandidateSummary (no favorites).
public struct ResearchCandidateSummary: Codable, Sendable, Equatable, Hashable {
    public var id: String
    public var title: String
    public var version: Int
    public var favoriteCount: Int
    public var duplicateCount: Int
    public var firstSeenAt: Time
    public var lastAddedAt: Time

    public init(
        id: String,
        title: String,
        version: Int,
        favoriteCount: Int,
        duplicateCount: Int,
        firstSeenAt: Time,
        lastAddedAt: Time
    ) {
        self.id = id
        self.title = title
        self.version = version
        self.favoriteCount = favoriteCount
        self.duplicateCount = duplicateCount
        self.firstSeenAt = firstSeenAt
        self.lastAddedAt = lastAddedAt
    }

    enum CodingKeys: String, CodingKey {
        case id
        case title
        case version
        case favoriteCount = "favorite_count"
        case duplicateCount = "duplicate_count"
        case firstSeenAt = "first_seen_at"
        case lastAddedAt = "last_added_at"
    }
}

/// SPEC §4.2 ResearchCandidateDetail. Summary fields are flattened on the wire.
public struct ResearchCandidateDetail: Codable, Sendable, Equatable {
    public var id: String
    public var title: String
    public var version: Int
    public var favoriteCount: Int
    public var duplicateCount: Int
    public var firstSeenAt: Time
    public var lastAddedAt: Time
    public var favorites: [ResearchSourceView]
    public var sourcesOmitted: Int

    public init(
        id: String,
        title: String,
        version: Int,
        favoriteCount: Int,
        duplicateCount: Int,
        firstSeenAt: Time,
        lastAddedAt: Time,
        favorites: [ResearchSourceView],
        sourcesOmitted: Int
    ) {
        self.id = id
        self.title = title
        self.version = version
        self.favoriteCount = favoriteCount
        self.duplicateCount = duplicateCount
        self.firstSeenAt = firstSeenAt
        self.lastAddedAt = lastAddedAt
        self.favorites = favorites
        self.sourcesOmitted = sourcesOmitted
    }

    public init(summary: ResearchCandidateSummary, favorites: [ResearchSourceView], sourcesOmitted: Int) {
        self.init(
            id: summary.id,
            title: summary.title,
            version: summary.version,
            favoriteCount: summary.favoriteCount,
            duplicateCount: summary.duplicateCount,
            firstSeenAt: summary.firstSeenAt,
            lastAddedAt: summary.lastAddedAt,
            favorites: favorites,
            sourcesOmitted: sourcesOmitted
        )
    }

    public var summary: ResearchCandidateSummary {
        ResearchCandidateSummary(
            id: id,
            title: title,
            version: version,
            favoriteCount: favoriteCount,
            duplicateCount: duplicateCount,
            firstSeenAt: firstSeenAt,
            lastAddedAt: lastAddedAt
        )
    }

    enum CodingKeys: String, CodingKey {
        case id
        case title
        case version
        case favoriteCount = "favorite_count"
        case duplicateCount = "duplicate_count"
        case firstSeenAt = "first_seen_at"
        case lastAddedAt = "last_added_at"
        case favorites
        case sourcesOmitted = "sources_omitted"
    }
}

/// SPEC §4.3 ResearchBriefView.
public struct ResearchBriefView: Codable, Sendable, Equatable {
    public var schemaVersion: Int
    public var question: String
    public var decision: String
    public var skill: String
    public var externalSources: Bool
    public var candidateID: String
    public var sources: [ResearchSourceView]
    public var sourcesOmitted: Int

    public init(
        schemaVersion: Int,
        question: String,
        decision: String,
        skill: String,
        externalSources: Bool,
        candidateID: String,
        sources: [ResearchSourceView],
        sourcesOmitted: Int
    ) {
        self.schemaVersion = schemaVersion
        self.question = question
        self.decision = decision
        self.skill = skill
        self.externalSources = externalSources
        self.candidateID = candidateID
        self.sources = sources
        self.sourcesOmitted = sourcesOmitted
    }

    enum CodingKeys: String, CodingKey {
        case schemaVersion = "schema_version"
        case question
        case decision
        case skill
        case externalSources = "external_sources"
        case candidateID = "candidate_id"
        case sources
        case sourcesOmitted = "sources_omitted"
    }
}

/// SPEC §8.1 ResearchCandidatesSnapshot.
public struct ResearchCandidatesSnapshot: Codable, Sendable, Equatable {
    public var candidates: [ResearchCandidateSummary]
    public var totalCount: Int
    public var truncated: Bool

    public init(candidates: [ResearchCandidateSummary], totalCount: Int, truncated: Bool) {
        self.candidates = candidates
        self.totalCount = totalCount
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case candidates
        case totalCount = "total_count"
        case truncated
    }
}

/// SPEC §8.1 research.changed data: summary replacement only.
public struct ResearchChangedData: Codable, Sendable, Equatable {
    public var candidates: [ResearchCandidateSummary]
    public var totalCount: Int
    public var truncated: Bool

    public init(candidates: [ResearchCandidateSummary], totalCount: Int, truncated: Bool) {
        self.candidates = candidates
        self.totalCount = totalCount
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case candidates
        case totalCount = "total_count"
        case truncated
    }
}

/// SPEC §8.1 research.list params.
public struct ResearchListParams: Codable, Sendable, Equatable {
    @Omittable public var candidateID: String?

    public init(candidateID: String? = nil) {
        self.candidateID = candidateID
    }

    enum CodingKeys: String, CodingKey {
        case candidateID = "candidate_id"
    }
}

/// SPEC §8.1: exactly one of candidates/candidate is present, selected by the request shape.
public struct ResearchListResult: Codable, Sendable, Equatable {
    @Omittable public var candidates: [ResearchCandidateSummary]?
    @Omittable public var candidate: ResearchCandidateDetail?
    public var totalCount: Int
    public var truncated: Bool

    public init(
        candidates: [ResearchCandidateSummary]? = nil,
        candidate: ResearchCandidateDetail? = nil,
        totalCount: Int,
        truncated: Bool
    ) {
        self.candidates = candidates
        self.candidate = candidate
        self.totalCount = totalCount
        self.truncated = truncated
    }

    enum CodingKeys: String, CodingKey {
        case candidates
        case candidate
        case totalCount = "total_count"
        case truncated
    }
}

/// SPEC §5.7 research.launch params.
public struct ResearchLaunchParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var candidateID: String
    public var expectedVersion: Int
    public var question: String
    public var decision: String
    public var assignTo: AssignTo
    public var skill: String
    @Omittable public var externalSources: Bool?
    @Omittable public var acknowledgeSourceLimit: Bool?

    public init(
        requestID: String? = nil,
        candidateID: String,
        expectedVersion: Int,
        question: String,
        decision: String,
        assignTo: AssignTo,
        skill: String,
        externalSources: Bool? = nil,
        acknowledgeSourceLimit: Bool? = nil
    ) {
        self.requestID = requestID
        self.candidateID = candidateID
        self.expectedVersion = expectedVersion
        self.question = question
        self.decision = decision
        self.assignTo = assignTo
        self.skill = skill
        self.externalSources = externalSources
        self.acknowledgeSourceLimit = acknowledgeSourceLimit
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case candidateID = "candidate_id"
        case expectedVersion = "expected_version"
        case question
        case decision
        case assignTo = "assign_to"
        case skill
        case externalSources = "external_sources"
        case acknowledgeSourceLimit = "acknowledge_source_limit"
    }
}

/// SPEC §5.7 research.launch result.
public struct ResearchLaunchResult: Codable, Sendable, Equatable {
    public var itemID: ItemID
    public var cursor: Int

    public init(itemID: ItemID, cursor: Int) {
        self.itemID = itemID
        self.cursor = cursor
    }

    enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
        case cursor
    }
}

/// SPEC §5.4 / §5.7 research.ignore params.
public struct ResearchIgnoreParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var candidateID: String
    public var expectedVersion: Int

    public init(requestID: String? = nil, candidateID: String, expectedVersion: Int) {
        self.requestID = requestID
        self.candidateID = candidateID
        self.expectedVersion = expectedVersion
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case candidateID = "candidate_id"
        case expectedVersion = "expected_version"
    }
}

/// SPEC §9.4 folo.pause params.
public struct FoloPauseParams: Codable, Sendable, Equatable {
    @Omittable public var requestID: String?
    public var paused: Bool

    public init(requestID: String? = nil, paused: Bool) {
        self.requestID = requestID
        self.paused = paused
    }

    enum CodingKeys: String, CodingKey {
        case requestID = "request_id"
        case paused
    }
}

/// SPEC §8.1 subscribe params. Missing or empty means no research declaration.
public struct SubscribeParams: Codable, Sendable, Equatable {
    @Omittable public var features: [String]?

    public init(features: [String]? = nil) {
        self.features = features
    }

    enum CodingKeys: String, CodingKey {
        case features
    }
}
