import Foundation

/// The App's whole read model: everything a snapshot carries (SPEC §6.6) plus deltas applied on top
/// (SPEC §6.6, AM-002). A snapshot is replaced atomically as one value.
public struct LoopbackSnapshot: Sendable, Equatable {
    /// The `event_cursor` the snapshot was read at (`snapshot.begin/end.rev`, §6.6).
    public private(set) var rev: Int
    public private(set) var counts: Counts
    public private(set) var items: [ItemID: ItemView]
    public private(set) var clients: [String: ClientView]
    public private(set) var sources: [String: SourceView]
    public private(set) var routes: [Route]
    public private(set) var settings: Settings
    public private(set) var service: ServiceView?
    public private(set) var log: [LogLine]
    /// AM-041: new-only candidate summaries from `snapshot.meta` / `research.changed`.
    public private(set) var researchCandidates: [ResearchCandidateSummary]
    public private(set) var researchTotalCount: Int
    public private(set) var researchTruncated: Bool

    /// The most recently applied delta `seq`; diagnostic only. Deltas are never dropped because of it:
    /// several events of one transaction share a `seq` (AM-002, §6.6).
    public private(set) var lastAppliedSeq: Int

    public static let empty = LoopbackSnapshot(
        rev: 0,
        counts: Counts(need: 0, pending: 0, running: 0, later: 0),
        items: [:],
        clients: [:],
        sources: [:],
        routes: [],
        settings: [:],
        service: nil,
        log: [],
        researchCandidates: [],
        researchTotalCount: 0,
        researchTruncated: false
    )

    public init(
        rev: Int,
        counts: Counts,
        items: [ItemID: ItemView],
        clients: [String: ClientView],
        sources: [String: SourceView],
        routes: [Route],
        settings: Settings,
        service: ServiceView?,
        log: [LogLine],
        researchCandidates: [ResearchCandidateSummary] = [],
        researchTotalCount: Int = 0,
        researchTruncated: Bool = false
    ) {
        self.rev = rev
        self.counts = counts
        self.items = items
        self.clients = clients
        self.sources = sources
        self.routes = routes
        self.settings = settings
        self.service = service
        self.log = log
        self.researchCandidates = researchCandidates
        self.researchTotalCount = researchTotalCount
        self.researchTruncated = researchTruncated
        self.lastAppliedSeq = rev
    }

    /// Builds the snapshot delivered by `snapshot.begin … snapshot.end` (§6.6).
    public init(begin: SnapshotBeginData, items: [ItemView], meta: SnapshotMetaData, end: SnapshotEndData) {
        self.init(
            rev: end.rev,
            counts: begin.counts,
            items: Dictionary(items.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest }),
            clients: Dictionary(meta.clients.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest }),
            sources: Dictionary(meta.sources.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest }),
            routes: meta.routes,
            settings: meta.settings,
            service: meta.service,
            log: meta.log,
            researchCandidates: meta.researchCandidates?.candidates ?? [],
            researchTotalCount: meta.researchCandidates?.totalCount ?? 0,
            researchTruncated: meta.researchCandidates?.truncated ?? false
        )
    }

    // MARK: - Deltas

    public enum DeltaOutcome: Sendable, Equatable {
        /// The event was applied.
        case applied
        /// `seq <= rev`: the snapshot already contains it (§6.6, AM-002).
        case alreadyInSnapshot
        /// A snapshot event outside an assembly session, or an event this model does not consume.
        case ignored
    }

    /// Applies one incremental event (§6.6).
    ///
    /// AM-002: a transaction's events share one `seq`; transactions increase strictly. The only legal
    /// drop is `seq <= rev` — never "seq is not greater than the previous event".
    @discardableResult
    public mutating func apply(event: EventPayload, seq: Int) -> DeltaOutcome {
        switch event {
        case .snapshotBegin, .snapshotItems, .snapshotMeta, .snapshotEnd, .unknown:
            return .ignored
        default:
            break
        }
        guard seq > rev else { return .alreadyInSnapshot }

        switch event {
        case .itemUpserted(let data):
            items[data.item.id] = data.item
        case .itemRemoved(let data):
            items.removeValue(forKey: data.itemID)
        case .clientUpserted(let data):
            clients[data.client.id] = data.client
        case .clientRemoved(let data):
            clients.removeValue(forKey: data.clientID)
        case .sourceUpserted(let data):
            sources[data.source.id] = data.source
        case .routesChanged(let data):
            routes = data.routes
        case .serviceChanged(let data):
            service = data.service
        case .settingsChanged(let data):
            settings = data.settings
        case .logAppended(let data):
            log.append(data.line)
            if log.count > 500 { log.removeFirst(log.count - 500) }
        case .countsChanged(let data):
            counts = data.counts
        case .notify:
            // Notifications are surfaced by the App layer; the read model keeps no copy (§12.4).
            break
        case .researchChanged(let data):
            researchCandidates = data.candidates
            researchTotalCount = data.totalCount
            researchTruncated = data.truncated
        case .snapshotBegin, .snapshotItems, .snapshotMeta, .snapshotEnd, .unknown:
            return .ignored
        }
        lastAppliedSeq = max(lastAppliedSeq, seq)
        return .applied
    }

    // MARK: - Group queries (§5.2, §11.2)

    /// Canonical task IDs encode the global item sequence (§4.2).
    public func items(in group: ItemGroup) -> [ItemView] {
        items.values
            .filter { $0.group == group }
            .sorted { lhs, rhs in
                if lhs.groupEnteredAt != rhs.groupEnteredAt { return lhs.groupEnteredAt > rhs.groupEnteredAt }
                if lhs.id.utf8.count != rhs.id.utf8.count { return lhs.id.utf8.count > rhs.id.utf8.count }
                return lhs.id > rhs.id
            }
    }

    public func count(in group: ItemGroup) -> Int {
        items.values.reduce(into: 0) { total, item in
            if item.group == group { total += 1 }
        }
    }

    public func item(id: ItemID) -> ItemView? { items[id] }

    /// Working set for the popover, in §11.2 order.
    public var need: [ItemView] { items(in: .need) }
    public var pending: [ItemView] { items(in: .pending) }
    public var running: [ItemView] { items(in: .running) }
    public var later: [ItemView] { items(in: .later) }
    public var done: [ItemView] { items(in: .done) }

    public var sortedClients: [ClientView] {
        clients.values.sorted { $0.name < $1.name }
    }

    public var sortedSources: [SourceView] {
        sources.values.sorted { $0.id < $1.id }
    }
}
