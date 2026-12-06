// Code shape mirrors server/internal/protocol (Go, source of truth). Keep in sync with the goldens
// under server/testdata/protocol; GoldenTests fails on any drift.

import Foundation

/// SPEC §6.6 `snapshot.begin` data
public struct SnapshotBeginData: Codable, Sendable, Equatable {
    public var rev: Int
    public var counts: Counts

    public init(
        rev: Int,
        counts: Counts
    ) {
        self.rev = rev
        self.counts = counts
    }

    enum CodingKeys: String, CodingKey {
        case rev
        case counts
    }
}

/// SPEC §6.6 `snapshot.items` data
public struct SnapshotItemsData: Codable, Sendable, Equatable {
    public var items: [ItemView]

    public init(
        items: [ItemView]
    ) {
        self.items = items
    }

    enum CodingKeys: String, CodingKey {
        case items
    }
}

/// SPEC §6.6 `snapshot.meta` data
public struct SnapshotMetaData: Codable, Sendable, Equatable {
    public var clients: [ClientView]
    public var sources: [SourceView]
    public var routes: [Route]
    public var settings: Settings
    public var service: ServiceView
    public var log: [LogLine]
    @Omittable public var researchCandidates: ResearchCandidatesSnapshot?

    public init(
        clients: [ClientView],
        sources: [SourceView],
        routes: [Route],
        settings: Settings,
        service: ServiceView,
        log: [LogLine],
        researchCandidates: ResearchCandidatesSnapshot? = nil
    ) {
        self.clients = clients
        self.sources = sources
        self.routes = routes
        self.settings = settings
        self.service = service
        self.log = log
        self.researchCandidates = researchCandidates
    }

    enum CodingKeys: String, CodingKey {
        case clients
        case sources
        case routes
        case settings
        case service
        case log
        case researchCandidates = "research_candidates"
    }
}

/// SPEC §6.6 `snapshot.end` data
public struct SnapshotEndData: Codable, Sendable, Equatable {
    public var rev: Int

    public init(
        rev: Int
    ) {
        self.rev = rev
    }

    enum CodingKeys: String, CodingKey {
        case rev
    }
}

/// SPEC §6.6 `item.upserted` data
public struct ItemUpsertedData: Codable, Sendable, Equatable {
    public var item: ItemView

    public init(
        item: ItemView
    ) {
        self.item = item
    }

    enum CodingKeys: String, CodingKey {
        case item
    }
}

/// SPEC §6.6 `item.removed` data
public struct ItemRemovedData: Codable, Sendable, Equatable {
    public var itemID: ItemID

    public init(
        itemID: ItemID
    ) {
        self.itemID = itemID
    }

    enum CodingKeys: String, CodingKey {
        case itemID = "item_id"
    }
}

/// SPEC §6.6 `client.upserted` data
public struct ClientUpsertedData: Codable, Sendable, Equatable {
    public var client: ClientView

    public init(
        client: ClientView
    ) {
        self.client = client
    }

    enum CodingKeys: String, CodingKey {
        case client
    }
}

/// SPEC §6.6 `client.removed` data
public struct ClientRemovedData: Codable, Sendable, Equatable {
    public var clientID: String

    public init(
        clientID: String
    ) {
        self.clientID = clientID
    }

    enum CodingKeys: String, CodingKey {
        case clientID = "client_id"
    }
}

/// SPEC §6.6 `source.upserted` data
public struct SourceUpsertedData: Codable, Sendable, Equatable {
    public var source: SourceView

    public init(
        source: SourceView
    ) {
        self.source = source
    }

    enum CodingKeys: String, CodingKey {
        case source
    }
}

/// SPEC §6.6 `routes.changed` data
public struct RoutesChangedData: Codable, Sendable, Equatable {
    public var routes: [Route]

    public init(
        routes: [Route]
    ) {
        self.routes = routes
    }

    enum CodingKeys: String, CodingKey {
        case routes
    }
}

/// SPEC §6.6 `service.changed` data
public struct ServiceChangedData: Codable, Sendable, Equatable {
    public var service: ServiceView

    public init(
        service: ServiceView
    ) {
        self.service = service
    }

    enum CodingKeys: String, CodingKey {
        case service
    }
}

/// SPEC §6.6 `settings.changed` data
public struct SettingsChangedData: Codable, Sendable, Equatable {
    public var settings: Settings

    public init(
        settings: Settings
    ) {
        self.settings = settings
    }

    enum CodingKeys: String, CodingKey {
        case settings
    }
}

/// SPEC §6.6 `log.appended` data
public struct LogAppendedData: Codable, Sendable, Equatable {
    public var line: LogLine

    public init(
        line: LogLine
    ) {
        self.line = line
    }

    enum CodingKeys: String, CodingKey {
        case line
    }
}

/// SPEC §6.6 `counts.changed` data
public struct CountsChangedData: Codable, Sendable, Equatable {
    public var counts: Counts

    public init(
        counts: Counts
    ) {
        self.counts = counts
    }

    enum CodingKeys: String, CodingKey {
        case counts
    }
}

/// SPEC §6.6 `notify` data
public struct NotifyData: Codable, Sendable, Equatable {
    public var notify: Notify

    public init(
        notify: Notify
    ) {
        self.notify = notify
    }

    enum CodingKeys: String, CodingKey {
        case notify
    }
}

/// SPEC §6.6 event data, decoded according to the envelope's `event` name.
public enum EventPayload: Sendable, Equatable {
    case snapshotBegin(SnapshotBeginData)
    case snapshotItems(SnapshotItemsData)
    case snapshotMeta(SnapshotMetaData)
    case snapshotEnd(SnapshotEndData)
    case itemUpserted(ItemUpsertedData)
    case itemRemoved(ItemRemovedData)
    case clientUpserted(ClientUpsertedData)
    case clientRemoved(ClientRemovedData)
    case sourceUpserted(SourceUpsertedData)
    case routesChanged(RoutesChangedData)
    case serviceChanged(ServiceChangedData)
    case settingsChanged(SettingsChangedData)
    case logAppended(LogAppendedData)
    case countsChanged(CountsChangedData)
    case notify(NotifyData)
    case researchChanged(ResearchChangedData)
    /// An event name this client does not know (forward compatibility); data kept verbatim.
    case unknown(event: String, data: JSONValue)

    /// The wire event name.
    public var event: String {
        switch self {
        case .snapshotBegin: EventName.snapshotBegin.rawValue
        case .snapshotItems: EventName.snapshotItems.rawValue
        case .snapshotMeta: EventName.snapshotMeta.rawValue
        case .snapshotEnd: EventName.snapshotEnd.rawValue
        case .itemUpserted: EventName.itemUpserted.rawValue
        case .itemRemoved: EventName.itemRemoved.rawValue
        case .clientUpserted: EventName.clientUpserted.rawValue
        case .clientRemoved: EventName.clientRemoved.rawValue
        case .sourceUpserted: EventName.sourceUpserted.rawValue
        case .routesChanged: EventName.routesChanged.rawValue
        case .serviceChanged: EventName.serviceChanged.rawValue
        case .settingsChanged: EventName.settingsChanged.rawValue
        case .logAppended: EventName.logAppended.rawValue
        case .countsChanged: EventName.countsChanged.rawValue
        case .notify: EventName.notify.rawValue
        case .researchChanged: EventName.researchChanged.rawValue
        case .unknown(let event, _): event
        }
    }

    /// Decodes `data` for the event named `event`.
    public static func decode<K: CodingKey>(event: String, from container: KeyedDecodingContainer<K>, forKey key: K) throws -> EventPayload {
        switch EventName(rawValue: event) {
        case .snapshotBegin: .snapshotBegin(try container.decode(SnapshotBeginData.self, forKey: key))
        case .snapshotItems: .snapshotItems(try container.decode(SnapshotItemsData.self, forKey: key))
        case .snapshotMeta: .snapshotMeta(try container.decode(SnapshotMetaData.self, forKey: key))
        case .snapshotEnd: .snapshotEnd(try container.decode(SnapshotEndData.self, forKey: key))
        case .itemUpserted: .itemUpserted(try container.decode(ItemUpsertedData.self, forKey: key))
        case .itemRemoved: .itemRemoved(try container.decode(ItemRemovedData.self, forKey: key))
        case .clientUpserted: .clientUpserted(try container.decode(ClientUpsertedData.self, forKey: key))
        case .clientRemoved: .clientRemoved(try container.decode(ClientRemovedData.self, forKey: key))
        case .sourceUpserted: .sourceUpserted(try container.decode(SourceUpsertedData.self, forKey: key))
        case .routesChanged: .routesChanged(try container.decode(RoutesChangedData.self, forKey: key))
        case .serviceChanged: .serviceChanged(try container.decode(ServiceChangedData.self, forKey: key))
        case .settingsChanged: .settingsChanged(try container.decode(SettingsChangedData.self, forKey: key))
        case .logAppended: .logAppended(try container.decode(LogAppendedData.self, forKey: key))
        case .countsChanged: .countsChanged(try container.decode(CountsChangedData.self, forKey: key))
        case .notify: .notify(try container.decode(NotifyData.self, forKey: key))
        case .researchChanged: .researchChanged(try container.decode(ResearchChangedData.self, forKey: key))
        case nil: .unknown(event: event, data: try container.decode(JSONValue.self, forKey: key))
        }
    }

    /// Encodes the associated data under `key`.
    public func encode<K: CodingKey>(to container: inout KeyedEncodingContainer<K>, forKey key: K) throws {
        switch self {
        case .snapshotBegin(let data): try container.encode(data, forKey: key)
        case .snapshotItems(let data): try container.encode(data, forKey: key)
        case .snapshotMeta(let data): try container.encode(data, forKey: key)
        case .snapshotEnd(let data): try container.encode(data, forKey: key)
        case .itemUpserted(let data): try container.encode(data, forKey: key)
        case .itemRemoved(let data): try container.encode(data, forKey: key)
        case .clientUpserted(let data): try container.encode(data, forKey: key)
        case .clientRemoved(let data): try container.encode(data, forKey: key)
        case .sourceUpserted(let data): try container.encode(data, forKey: key)
        case .routesChanged(let data): try container.encode(data, forKey: key)
        case .serviceChanged(let data): try container.encode(data, forKey: key)
        case .settingsChanged(let data): try container.encode(data, forKey: key)
        case .logAppended(let data): try container.encode(data, forKey: key)
        case .countsChanged(let data): try container.encode(data, forKey: key)
        case .notify(let data): try container.encode(data, forKey: key)
        case .researchChanged(let data): try container.encode(data, forKey: key)
        case .unknown(_, let data): try container.encode(data, forKey: key)
        }
    }
}
