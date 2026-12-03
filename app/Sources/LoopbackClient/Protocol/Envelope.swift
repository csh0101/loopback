import Foundation

/// SPEC §6.2 request envelope. Absent `params` means `{}`.
public struct RequestEnvelope<Params: Codable & Sendable & Equatable>: Codable, Sendable, Equatable {
    public var v: Int
    public var id: String
    public var method: MethodName
    @Omittable public var token: String?
    @Omittable public var params: Params?

    public init(v: Int = protocolVersion, id: String, method: MethodName, token: String? = nil, params: Params? = nil) {
        self.v = v
        self.id = id
        self.method = method
        self.token = token
        self.params = params
    }

    enum CodingKeys: String, CodingKey {
        case v, id, method, token, params
    }
}

extension RequestEnvelope {
    /// Builds a typed request for `M`.
    public static func make<M: MethodSpec>(_ spec: M.Type, id: String, token: String? = nil, params: Params?) -> Self
    where M.Params == Params {
        Self(id: id, method: M.method, token: token, params: params)
    }
}

/// SPEC §6.2 response envelope: `ok == true` carries `result`, otherwise `error`.
public struct ResponseEnvelope<Result: Codable & Sendable & Equatable>: Codable, Sendable, Equatable {
    public var v: Int
    public var id: String
    public var ok: Bool
    public var result: Result?
    public var error: ProtocolError?

    public init(v: Int = protocolVersion, id: String, ok: Bool, result: Result? = nil, error: ProtocolError? = nil) {
        self.v = v
        self.id = id
        self.ok = ok
        self.result = result
        self.error = error
    }

    enum CodingKeys: String, CodingKey {
        case v, id, ok, result, error
    }

    public init(from decoder: any Decoder) throws {
        let fields = try decoder.container(keyedBy: CodingKeys.self)
        v = try fields.decode(Int.self, forKey: .v)
        id = try fields.decode(String.self, forKey: .id)
        ok = try fields.decode(Bool.self, forKey: .ok)
        guard !fields.contains(ok ? .error : .result) else {
            throw DecodingError.dataCorruptedError(forKey: .ok, in: fields, debugDescription: "result/error disagree with ok")
        }
        result = ok ? try fields.decode(Result.self, forKey: .result) : nil
        error = ok ? nil : try fields.decode(ProtocolError.self, forKey: .error)
    }

    /// The result on success, or the protocol error thrown on failure.
    public func get() throws(ProtocolError) -> Result {
        if ok, let result { return result }
        throw error ?? ProtocolError(code: .internal, message: "malformed response envelope")
    }
}

/// SPEC §6.2 / §6.6 event envelope; `data` is decoded according to `event`.
/// For snapshot events `seq` is the snapshot rev; otherwise the event_cursor (§6.7).
public struct EventEnvelope: Codable, Sendable, Equatable {
    public var v: Int
    public var seq: Int
    public var payload: EventPayload

    /// The wire event name.
    public var event: String { payload.event }

    public init(v: Int = protocolVersion, seq: Int, payload: EventPayload) {
        self.v = v
        self.seq = seq
        self.payload = payload
    }

    enum CodingKeys: String, CodingKey {
        case v, event, seq, data
    }

    public init(from decoder: any Decoder) throws {
        let container = try decoder.container(keyedBy: CodingKeys.self)
        v = try container.decode(Int.self, forKey: .v)
        seq = try container.decode(Int.self, forKey: .seq)
        let event = try container.decode(String.self, forKey: .event)
        payload = try EventPayload.decode(event: event, from: container, forKey: .data)
    }

    public func encode(to encoder: any Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        try container.encode(v, forKey: .v)
        try container.encode(event, forKey: .event)
        try container.encode(seq, forKey: .seq)
        try payload.encode(to: &container, forKey: .data)
    }
}

/// Peek at the first fields of an incoming line to route it (SPEC §6.2: responses carry `ok`, events carry `event`).
public struct EnvelopeHeader: Decodable, Sendable, Equatable {
    public var v: Int
    public var id: String?
    public var ok: Bool?
    public var event: String?

    /// True for an event envelope.
    public var isEvent: Bool { event != nil }
}
