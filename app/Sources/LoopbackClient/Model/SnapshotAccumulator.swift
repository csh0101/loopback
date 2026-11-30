import Foundation

/// Assembles the snapshot delivered by `subscribe` (SPEC §6.6):
/// `snapshot.begin` → `snapshot.items`* → `snapshot.meta` → `snapshot.end`, then forward deltas.
///
/// Deltas that arrive while the snapshot is being assembled are buffered and returned with the
/// finished snapshot: the service is supposed to hold them back until `snapshot.end`, but a client
/// must not lose them if that ordering ever breaks (AM-002: only `seq <= rev` may be dropped).
public struct SnapshotAccumulator: Sendable, Equatable {
    public enum Outcome: Sendable, Equatable {
        /// A snapshot part was consumed (including a delta buffered during assembly).
        case snapshotPart
        /// An incremental event outside an assembly; apply it to the read model (§6.6).
        case delta(EventEnvelope)
        /// `snapshot.end`: replace the model with this snapshot, then apply `pending` in order.
        case snapshot(LoopbackSnapshot, pending: [EventEnvelope])
        /// The service violated §6.6 (e.g. `snapshot.end` without `begin`); the assembly is dropped.
        case inconsistent(String)
    }

    private var completed = false
    private var begin: SnapshotBeginData?
    private var items: [ItemView] = []
    private var meta: SnapshotMetaData?
    private var buffered: [EventEnvelope] = []

    public init() {}

    /// True while a snapshot is being assembled.
    public var isAssembling: Bool { begin != nil }

    public mutating func reset() {
        completed = false
        begin = nil
        items.removeAll()
        meta = nil
        buffered.removeAll()
    }

    public mutating func feed(_ envelope: EventEnvelope) -> Outcome {
        switch envelope.payload {
        case .snapshotBegin(let data):
            guard begin == nil, !completed, envelope.seq == data.rev else {
                return .inconsistent("unexpected snapshot.begin")
            }
            begin = data
            return .snapshotPart

        case .snapshotItems(let data):
            guard begin?.rev == envelope.seq, meta == nil else {
                return .inconsistent("snapshot.items without snapshot.begin")
            }
            items.append(contentsOf: data.items)
            return .snapshotPart

        case .snapshotMeta(let data):
            guard begin?.rev == envelope.seq, meta == nil else {
                return .inconsistent("snapshot.meta without snapshot.begin")
            }
            meta = data
            return .snapshotPart

        case .snapshotEnd(let data):
            guard let begin else {
                return .inconsistent("snapshot.end without snapshot.begin")
            }
            guard let meta else {
                reset()
                return .inconsistent("snapshot.end without snapshot.meta")
            }
            guard data.rev == begin.rev, envelope.seq == begin.rev else {
                reset()
                return .inconsistent("snapshot.end rev \(data.rev) != snapshot.begin rev \(begin.rev)")
            }
            let snapshot = LoopbackSnapshot(begin: begin, items: items, meta: meta, end: data)
            let pending = buffered
            reset()
            completed = true
            return .snapshot(snapshot, pending: pending)

        default:
            if begin != nil {
                // Hold it until the snapshot is in place (§6.6: deltas follow snapshot.end).
                if envelope.seq > (begin?.rev ?? 0) {
                    buffered.append(envelope)
                }
                return .snapshotPart
            }
            guard completed else { return .inconsistent("delta before snapshot.begin") }
            return .delta(envelope)
        }
    }
}
