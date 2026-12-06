import Foundation

/// Wire decoding policy. Protocol tests and external callers use plain `JSONDecoder`, which keeps
/// the closed-set validation in `invalid.json`. The App explicitly opts into retaining unknown enum
/// raw values as defense in depth; this never replaces the server's per-connection filtering (§8.5).
public enum LoopbackDecoder {
    public static let lenientUnknownEnumsKey = CodingUserInfoKey(rawValue: "dev.loopback.lenientUnknownEnums")!

    /// The App's decoder: unknown enum values are retained and marked `isKnown == false`.
    public static func make() -> JSONDecoder {
        let decoder = JSONDecoder()
        decoder.userInfo[lenientUnknownEnumsKey] = true
        return decoder
    }

    static func checkKnown(_ known: Bool, rawValue: String, decoder: any Decoder) throws {
        if known || decoder.userInfo[lenientUnknownEnumsKey] as? Bool == true { return }
        throw DecodingError.dataCorrupted(DecodingError.Context(codingPath: decoder.codingPath,
                                                               debugDescription: "unknown enum value is not allowed by the strict decoder: \(rawValue)",
                                                               underlyingError: nil))
    }
}
