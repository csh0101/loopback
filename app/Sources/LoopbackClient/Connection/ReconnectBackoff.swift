import Foundation

/// SPEC §18.12: reconnect with exponential backoff from 0.5 s up to 10 s.
public struct ReconnectBackoff: Sendable, Equatable {
    public var initial: Duration
    public var maximum: Duration

    private var attempts = 0

    public init(initial: Duration = .milliseconds(500), maximum: Duration = .seconds(10)) {
        self.initial = initial
        self.maximum = maximum
    }

    /// The delay before the next attempt: `initial × 2^n`, capped at `maximum`.
    public mutating func next() -> Duration {
        let initialSeconds = Self.seconds(initial)
        let maximumSeconds = Self.seconds(maximum)
        let factor = pow(2.0, Double(min(attempts, 32)))
        attempts += 1
        let delay = min(max(initialSeconds * factor, initialSeconds), maximumSeconds)
        return Self.duration(seconds: delay)
    }

    /// Called after a successful connection: the next failure starts from 0.5 s again.
    public mutating func reset() {
        attempts = 0
    }

    public var attemptCount: Int { attempts }

    private static func seconds(_ duration: Duration) -> Double {
        let components = duration.components
        return Double(components.seconds) + Double(components.attoseconds) / 1e18
    }

    private static func duration(seconds: Double) -> Duration {
        .seconds(seconds)
    }
}
