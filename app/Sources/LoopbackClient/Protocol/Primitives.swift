import Foundation

/// SPEC §6.9 current protocol version (`v` in every envelope).
public let protocolVersion = 1

/// SPEC §6.4 `type Id`: canonical item id `task_NNN` (§4.2).
public typealias ItemID = String

/// SPEC §6.4 free-form `object` (SourceView.config, TimelineEvent.data, error details).
public typealias JSONObject = [String: JSONValue]

/// SPEC §6.4 Settings (§14.2): a flat map whose values are bool, string or number.
public typealias Settings = [String: SettingValue]

/// SPEC §6.4 `T | null` fields: the key must be present; `null` decodes to nil and nil encodes as `null`.
///
/// Plain `T?` properties (synthesized `decodeIfPresent` / `encodeIfPresent`) are reserved for
/// `field?: T` (may be absent).
@propertyWrapper
public struct Nullable<Value: Codable & Sendable & Equatable>: Codable, Sendable, Equatable {
    public var wrappedValue: Value?

    public init(wrappedValue: Value?) {
        self.wrappedValue = wrappedValue
    }

    public init(from decoder: any Decoder) throws {
        let container = try decoder.singleValueContainer()
        wrappedValue = container.decodeNil() ? nil : try container.decode(Value.self)
    }

    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        if let wrappedValue {
            try container.encode(wrappedValue)
        } else {
            try container.encodeNil()
        }
    }
}

/// SPEC §6.4 `type Time = string` (§4.2): UTC RFC 3339 with milliseconds. Keeps the exact wire string.
public struct Time: Codable, Hashable, Sendable, Comparable, CustomStringConvertible {
    /// The wire string, e.g. `2026-12-01T08:00:00.000Z`.
    public var rawValue: String

    public init(rawValue: String) {
        self.rawValue = rawValue
    }

    /// Formats `date` in the canonical protocol form (UTC, millisecond precision).
    public init(_ date: Date) {
        rawValue = date.formatted(Self.fractional)
    }

    /// The parsed instant, or nil if `rawValue` is not RFC 3339.
    public var date: Date? {
        (try? Self.fractional.parse(rawValue)) ?? (try? Self.whole.parse(rawValue))
    }

    public var description: String { rawValue }

    /// Orders by instant when both parse, otherwise by the raw string.
    public static func < (lhs: Time, rhs: Time) -> Bool {
        if let l = lhs.date, let r = rhs.date { return l < r }
        return lhs.rawValue < rhs.rawValue
    }

    public init(from decoder: any Decoder) throws {
        let container = try decoder.singleValueContainer()
        rawValue = try container.decode(String.self)
        guard rawValue.range(of: #"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{3}Z$"#, options: .regularExpression) != nil, date != nil else {
            throw DecodingError.dataCorruptedError(in: container, debugDescription: "expected RFC 3339 UTC milliseconds")
        }
    }

    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(rawValue)
    }

    private static let fractional = Date.ISO8601FormatStyle(includingFractionalSeconds: true, timeZone: .gmt)
    private static let whole = Date.ISO8601FormatStyle(includingFractionalSeconds: false, timeZone: .gmt)
}

/// SPEC §6.4 arbitrary JSON value (`unknown` / free-form objects). Integral values retain 64-bit precision.
public enum JSONValue: Codable, Sendable, Equatable, Hashable {
    case null
    case bool(Bool)
    case integer(Int64)
    case number(Double)
    case string(String)
    case array([JSONValue])
    case object([String: JSONValue])

    public init(from decoder: any Decoder) throws {
        let container = try decoder.singleValueContainer()
        if container.decodeNil() {
            self = .null
        } else if let value = try? container.decode(Bool.self) {
            self = .bool(value)
        } else if let value = try? container.decode(Int64.self) {
            self = .integer(value)
        } else if let value = try? container.decode(Double.self) {
            self = .number(value)
        } else if let value = try? container.decode(String.self) {
            self = .string(value)
        } else if let value = try? container.decode([JSONValue].self) {
            self = .array(value)
        } else if let value = try? container.decode([String: JSONValue].self) {
            self = .object(value)
        } else {
            throw DecodingError.dataCorruptedError(in: container, debugDescription: "unsupported JSON value")
        }
    }

    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .null: try container.encodeNil()
        case .bool(let value): try container.encode(value)
        case .integer(let value): try container.encode(value)
        case .number(let value): try container.encode(value)
        case .string(let value): try container.encode(value)
        case .array(let value): try container.encode(value)
        case .object(let value): try container.encode(value)
        }
    }

    public var stringValue: String? { if case .string(let v) = self { v } else { nil } }
    public var doubleValue: Double? {
        switch self {
        case .integer(let value): Double(value)
        case .number(let value): value
        default: nil
        }
    }
    public var intValue: Int? {
        if case .integer(let value) = self { return Int(exactly: value) }
        return doubleValue.flatMap { Int(exactly: $0) }
    }
    public var boolValue: Bool? { if case .bool(let v) = self { v } else { nil } }
    public var isNull: Bool { self == .null }
}

/// SPEC §6.4 Settings value (§14.2): bool, integer, other number, or string.
public enum SettingValue: Codable, Sendable, Equatable, Hashable {
    case bool(Bool)
    case int(Int)
    case double(Double)
    case string(String)

    public init(from decoder: any Decoder) throws {
        let container = try decoder.singleValueContainer()
        if let value = try? container.decode(Bool.self) {
            self = .bool(value)
        } else if let value = try? container.decode(Int.self) {
            self = .int(value)
        } else if let value = try? container.decode(Double.self) {
            self = .double(value)
        } else if let value = try? container.decode(String.self) {
            self = .string(value)
        } else {
            throw DecodingError.dataCorruptedError(in: container, debugDescription: "setting value must be bool, number or string")
        }
    }

    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        switch self {
        case .bool(let value): try container.encode(value)
        case .int(let value): try container.encode(value)
        case .double(let value): try container.encode(value)
        case .string(let value): try container.encode(value)
        }
    }

    public var boolValue: Bool? { if case .bool(let v) = self { v } else { nil } }
    public var stringValue: String? { if case .string(let v) = self { v } else { nil } }
    public var intValue: Int? {
        switch self {
        case .int(let v): v
        case .double(let v): Int(exactly: v)
        default: nil
        }
    }
}

extension ItemState {
    /// SPEC §5.1 / §5.2 pure state → group mapping.
    public var group: ItemGroup {
        switch self {
        case .waitingInput, .awaitingReview, .todo, .alertOpen: .need
        case .pending: .pending
        case .inProgress: .running
        case .snoozed, .waitingOn: .later
        case .done: .done
        case .resolved: .hidden
        }
    }
}

/// SPEC §6.4 optional, non-null field. A present key must decode as Value.
@propertyWrapper
public struct Omittable<Value: Codable & Sendable & Equatable>: Codable, Sendable, Equatable {
    public var wrappedValue: Value?

    public init(wrappedValue: Value?) { self.wrappedValue = wrappedValue }

    public init(from decoder: any Decoder) throws {
        wrappedValue = try decoder.singleValueContainer().decode(Value.self)
    }

    public func encode(to encoder: any Encoder) throws {
        var container = encoder.singleValueContainer()
        try container.encode(wrappedValue)
    }
}

extension KeyedDecodingContainer {
    func decode<T>(_ type: Omittable<T>.Type, forKey key: Key) throws -> Omittable<T> {
        guard contains(key) else { return Omittable(wrappedValue: nil) }
        return Omittable(wrappedValue: try decode(T.self, forKey: key))
    }
}

extension KeyedEncodingContainer {
    mutating func encode<T>(_ value: Omittable<T>, forKey key: Key) throws {
        try encodeIfPresent(value.wrappedValue, forKey: key)
    }
}
