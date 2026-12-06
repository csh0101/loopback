import Foundation
import Observation

/// The App's observable read model (SPEC §11, §18.12). The UI layer (P17–P20) only reads this and
/// sends commands through `LoopbackClient`.
///
/// All state lives in one `LoopbackSnapshot` value, so a snapshot replacement (§6.6) is atomic from
/// SwiftUI's point of view: exactly one stored property changes.
@MainActor
@Observable
public final class LoopbackModel {
    /// The whole read model; replaced as a unit after `snapshot.end` and mutated by deltas.
    public private(set) var snapshot: LoopbackSnapshot = .empty
    /// SPEC §15 / §11.2 connection state.
    public private(set) var connection: ConnectionState = .connecting
    /// True while the list shows the last snapshot after a disconnect: it is grayed out and every
    /// action is disabled (§11.2 "列表显示最后一次快照，整体置灰").
    public private(set) var isStale: Bool = true
    /// `server_version` from `hello` (§6.5.5).
    public private(set) var serverVersion: String?
    /// `hello.result.features` (AM-041): the service's implemented capabilities.
    public private(set) var serverFeatures: [String] = []
    /// The last failure, for the banner's detail line (§11.2, §16).
    public private(set) var lastErrorMessage: String?
    /// Notifications pushed by `notify` events (§12.4); the App shows them and calls
    /// `LoopbackClient.acknowledge(ids:)`.
    public private(set) var notifications: [Notify] = []

    public init() {}

    // MARK: - Snapshot and deltas

    /// Replaces the model atomically when `snapshot.end` arrives (§6.6, §18.12), then clears the
    /// stale flag: the last disconnect no longer affects the list.
    public func replace(with snapshot: LoopbackSnapshot) {
        self.snapshot = snapshot
        isStale = false
    }

    /// Applies one delta. Returns whether it changed the model.
    @discardableResult
    public func apply(event: EventPayload, seq: Int) -> LoopbackSnapshot.DeltaOutcome {
        if case .notify(let data) = event {
            // Notifications are not part of the read model; they are surfaced separately (§12.4).
            // Only accept them when they are newer than the snapshot boundary (§6.6, AM-002).
            guard seq > snapshot.rev else { return .alreadyInSnapshot }
            notifications.append(data.notify)
            return .applied
        }
        return snapshot.apply(event: event, seq: seq)
    }

    /// Marks the read model as stale after a disconnect (§11.2, §18.12 "on disconnect: gray out").
    public func markDisconnected(error: String? = nil) {
        isStale = true
        if let error { lastErrorMessage = error }
    }

    public func setConnectionState(_ state: ConnectionState) {
        connection = state
    }

    public func noteServerVersion(_ version: String?) {
        serverVersion = version
    }

    public func noteServerFeatures(_ features: [String]) {
        serverFeatures = features
    }

    public func noteError(_ message: String?) {
        lastErrorMessage = message
    }

    /// The App has shown these notifications; `LoopbackClient.acknowledge(ids:)` reports them (§12.4).
    public func takeNotifications() -> [Notify] {
        let taken = notifications
        notifications.removeAll()
        return taken
    }

    // MARK: - Group accessors (§5.2, §11.2)

    public var counts: Counts { snapshot.counts }
    public var items: [ItemID: ItemView] { snapshot.items }
    public var clients: [ClientView] { snapshot.sortedClients }
    public var sources: [SourceView] { snapshot.sortedSources }
    public var routes: [Route] { snapshot.routes }
    public var settings: Settings { snapshot.settings }
    public var service: ServiceView? { snapshot.service }
    public var log: [LogLine] { snapshot.log }
    public var rev: Int { snapshot.rev }
    public var researchCandidates: [ResearchCandidateSummary] { snapshot.researchCandidates }
    public var researchTotalCount: Int { snapshot.researchTotalCount }
    public var researchTruncated: Bool { snapshot.researchTruncated }
    public var researchEnabled: Bool { serverFeatures.contains(featureResearch) }

    public var need: [ItemView] { snapshot.need }
    public var pending: [ItemView] { snapshot.pending }
    public var running: [ItemView] { snapshot.running }
    public var later: [ItemView] { snapshot.later }
    public var done: [ItemView] { snapshot.done }

    public func item(id: ItemID) -> ItemView? { snapshot.item(id: id) }

    public func items(in group: ItemGroup) -> [ItemView] { snapshot.items(in: group) }

    public func count(in group: ItemGroup) -> Int { snapshot.count(in: group) }

    /// The source driving the popover subtitle (§11.2).
    public var subtitle: String {
        if counts.need > 0 { return "\(counts.need) 件待处理" }
        if counts.running > 0 { return "\(counts.running) 个执行中" }
        if counts.pending > 0 { return "\(counts.pending) 件待领取" }
        if counts.later > 0 { return "\(counts.later) 件稍后处理" }
        return "全部已闭环"
    }

    /// True when the service is paused or a source is unhealthy (§11.2 status bar).
    public var hasServiceWarning: Bool {
        guard let service else { return false }
        return !service.accepting
    }

    /// Sources in a bad state, in the sense of §11.2's status bar.
    public var unhealthySources: [SourceView] {
        snapshot.sources.values.filter { source in
            switch source.sourceStatus {
            case .authFailed, .secretUnavailable, .error:
                true
            default:
                false
            }
        }.sorted { $0.id < $1.id }
    }
}
