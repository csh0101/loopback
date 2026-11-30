import Foundation
import CryptoKit

/// SPEC §14.1 static paths shared by the App and the CLI.
///
/// The Go implementation (`server/internal/config`, P04) is the source of truth; this Swift copy
/// must agree with it on the golden samples in `server/testdata/paths` (P-12). The Swift side is
/// written directly from §14.1 until P04 lands (PACKAGES P06 notes).
public struct LoopbackPaths: Sendable, Equatable {
    /// `paths.data_dir`
    public var dataDir: String
    /// `paths.socket`
    public var socketPath: String
    /// `paths.ui_token`
    public var uiTokenPath: String
    /// `paths.config_dir` (CLI only; nil for the App).
    public var configDir: String?
    /// The degraded-mode diagnostic socket (AM-003): `/tmp/loopback-<uid>-diag/d.sock`. The App falls
    /// back to it when the configured socket cannot be connected, and only runs `hello` + `status`.
    public var diagnosticSocketPath: String

    public init(
        dataDir: String,
        socketPath: String,
        uiTokenPath: String,
        configDir: String? = nil,
        diagnosticSocketPath: String? = nil
    ) {
        self.dataDir = dataDir
        self.socketPath = socketPath
        self.uiTokenPath = uiTokenPath
        self.configDir = configDir
        self.diagnosticSocketPath = diagnosticSocketPath
            ?? "/tmp/loopback-\(geteuid())-diag/d.sock"
    }
}

/// Which process is resolving the paths. Only the CLI uses `paths.config_dir` (§14.1).
public enum LoopbackClientRole: Sendable, Equatable {
    case app
    case cli
}

/// A problem with the §14.1 fallback socket directory.
public enum FallbackDirectoryProblem: String, Sendable, Equatable {
    case notADirectory
    case symlink
    case notOwnedByUser
    case insecurePermissions
}

/// SPEC §14.1 config errors. The server reports these as a degraded service (§16 F8); the App shows
/// the concrete reason and must not guess a different location.
public enum LoopbackPathError: Error, Equatable, Sendable {
    case dataDirNotAbsolute(String)
    case explicitSocketPathNotAbsolute(String)
    case explicitSocketPathTooLong(path: String, bytes: Int, limit: Int)
    case fallbackDirectoryInvalid(path: String, problem: FallbackDirectoryProblem)
    case configFileInvalid(path: String, reason: String)

    /// A short Chinese sentence for the App banner (§16 F8).
    public var message: String {
        switch self {
        case .dataDirNotAbsolute(let path):
            "配置错误：数据目录必须是绝对路径（\(path)）"
        case .explicitSocketPathNotAbsolute(let path):
            "配置错误：socket 路径必须是绝对路径（\(path)）"
        case .explicitSocketPathTooLong(let path, let bytes, let limit):
            "配置错误：socket 路径超过 \(limit) 字节（\(path) 有 \(bytes) 字节）"
        case .fallbackDirectoryInvalid(let path, let problem):
            switch problem {
            case .notADirectory: "配置错误：回退目录不是目录（\(path)）"
            case .symlink: "配置错误：回退目录是符号链接（\(path)）"
            case .notOwnedByUser: "配置错误：回退目录不属于当前用户（\(path)）"
            case .insecurePermissions: "配置错误：回退目录权限不是 0700（\(path)）"
            }
        case .configFileInvalid(let path, let reason):
            "配置错误：\(path) 无法解析（\(reason)）"
        }
    }
}

extension LoopbackPathError: LocalizedError {
    public var errorDescription: String? { message }
}

/// Filesystem facts the resolver needs. Injectable so tests can simulate a directory owned by
/// another uid without running as another user.
public struct FileProbe: Sendable {
    public struct Status: Sendable, Equatable {
        public var exists: Bool
        public var isDirectory: Bool
        public var isSymbolicLink: Bool
        public var ownerUID: UInt32
        public var mode: UInt16

        public init(exists: Bool, isDirectory: Bool, isSymbolicLink: Bool, ownerUID: UInt32, mode: UInt16) {
            self.exists = exists
            self.isDirectory = isDirectory
            self.isSymbolicLink = isSymbolicLink
            self.ownerUID = ownerUID
            self.mode = mode
        }
    }

    public var lstat: @Sendable (String) -> Status

    public init(lstat: @escaping @Sendable (String) -> Status) {
        self.lstat = lstat
    }

    /// `lstat(2)` on the real filesystem.
    public static let live = FileProbe { path in
        var info = stat()
        guard Darwin.lstat(path, &info) == 0 else {
            return Status(exists: false, isDirectory: false, isSymbolicLink: false, ownerUID: 0, mode: 0)
        }
        return Status(
            exists: true,
            isDirectory: (info.st_mode & S_IFMT) == S_IFDIR,
            isSymbolicLink: (info.st_mode & S_IFMT) == S_IFLNK,
            ownerUID: info.st_uid,
            mode: UInt16(info.st_mode & 0o777)
        )
    }
}

/// The inputs of §14.1 resolution: environment variables plus the process facts they fall back to.
public struct LoopbackPathEnvironment: Sendable {
    public var dataDir: String?
    public var socket: String?
    public var configDir: String?
    public var homeDirectory: String
    public var effectiveUserID: UInt32

    public init(
        dataDir: String? = nil,
        socket: String? = nil,
        configDir: String? = nil,
        homeDirectory: String,
        effectiveUserID: UInt32
    ) {
        self.dataDir = dataDir
        self.socket = socket
        self.configDir = configDir
        self.homeDirectory = homeDirectory
        self.effectiveUserID = effectiveUserID
    }

    /// Reads `LOOPBACK_DATA_DIR`, `LOOPBACK_SOCKET`, `LOOPBACK_CONFIG_DIR`, `$HOME` and `geteuid()`.
    public static func current() -> LoopbackPathEnvironment {
        let env = ProcessInfo.processInfo.environment
        let home = env["HOME"] ?? NSHomeDirectory()
        return LoopbackPathEnvironment(
            dataDir: env["LOOPBACK_DATA_DIR"],
            socket: env["LOOPBACK_SOCKET"],
            configDir: env["LOOPBACK_CONFIG_DIR"],
            homeDirectory: home,
            effectiveUserID: geteuid()
        )
    }
}

/// SPEC §14.1: environment > `<data_dir>/config.toml` (optional) > defaults.
///
/// `paths.data_dir` comes from the environment or the default only: the config file lives inside the
/// data directory, so it cannot choose that directory in the first place. The config file may set
/// `paths.socket` (and, for the CLI, `paths.config_dir`), written either as a `[paths]` table or as a
/// dotted top-level key. Every accepted value is a string (§14.1 "校验" column).
public struct LoopbackPathResolver: Sendable {
    /// `sun_path` is 104 bytes on Darwin; a path needs one byte for the terminating NUL.
    public static let maximumSocketPathBytes = 103

    public var environment: LoopbackPathEnvironment
    public var files: FileProbe

    public init(environment: LoopbackPathEnvironment, files: FileProbe = .live) {
        self.environment = environment
        self.files = files
    }

    public func resolve(for role: LoopbackClientRole = .app) throws(LoopbackPathError) -> LoopbackPaths {
        let dataDir: String
        if let raw = environment.dataDir {
            guard raw.hasPrefix("/") else { throw .dataDirNotAbsolute(raw) }
            dataDir = Self.normalize(raw)
        } else {
            dataDir = Self.normalize(environment.homeDirectory + "/Library/Application Support/Loopback")
        }
        guard dataDir != "" else { throw .dataDirNotAbsolute(environment.dataDir ?? "") }

        let config = try readConfig(dataDir: dataDir)

        // §14.1 priority: explicit environment value, then config.toml, then the default.
        let explicitSocket = environment.socket ?? config.socket
        let socketPath: String
        if let explicit = explicitSocket {
            let normalized = Self.normalize(explicit)
            let bytes = normalized.utf8.count
            guard bytes <= Self.maximumSocketPathBytes else {
                throw .explicitSocketPathTooLong(
                    path: normalized,
                    bytes: bytes,
                    limit: Self.maximumSocketPathBytes
                )
            }
            guard normalized.hasPrefix("/") else {
                throw .explicitSocketPathNotAbsolute(normalized)
            }
            socketPath = normalized
        } else {
            let candidate = Self.normalize(dataDir + "/run/loopbackd.sock")
            if candidate.utf8.count > Self.maximumSocketPathBytes {
                socketPath = try fallbackSocketPath(dataDir: dataDir)
            } else {
                socketPath = candidate
            }
        }

        let configDir: String?
        if role == .cli {
            let raw = environment.configDir ?? config.configDir ?? (environment.homeDirectory + "/.config/loopback")
            guard raw.hasPrefix("/") else {
                throw .configFileInvalid(path: dataDir + "/config.toml", reason: "paths.config_dir 必须是绝对路径")
            }
            configDir = Self.normalize(raw)
        } else {
            configDir = nil
        }

        return LoopbackPaths(
            dataDir: dataDir,
            socketPath: socketPath,
            uiTokenPath: dataDir + "/ui.token",
            configDir: configDir,
            diagnosticSocketPath: "/tmp/loopback-\(environment.effectiveUserID)-diag/d.sock"
        )
    }

    /// `/tmp/loopback-<uid>-<hex8(sha256(data_dir))>/s.sock` (§14.1).
    public func fallbackSocketPath(dataDir: String) throws(LoopbackPathError) -> String {
        let digest = SHA256.hash(data: Data(dataDir.utf8))
        let hex = digest.map { String(format: "%02x", $0) }.joined().prefix(8)
        let directory = "/tmp/loopback-\(environment.effectiveUserID)-\(hex)"

        let status = files.lstat(directory)
        if status.exists {
            if status.isSymbolicLink {
                throw .fallbackDirectoryInvalid(path: directory, problem: .symlink)
            }
            guard status.isDirectory else {
                throw .fallbackDirectoryInvalid(path: directory, problem: .notADirectory)
            }
            guard status.ownerUID == environment.effectiveUserID else {
                throw .fallbackDirectoryInvalid(path: directory, problem: .notOwnedByUser)
            }
            guard status.mode == 0o700 else {
                throw .fallbackDirectoryInvalid(path: directory, problem: .insecurePermissions)
            }
        }
        // Absent is not an error: the App resolves the socket before the service has started (§11.2).
        return directory + "/s.sock"
    }

    // MARK: - config.toml

    struct ConfigFile {
        var socket: String?
        var configDir: String?
    }

    private func readConfig(dataDir: String) throws(LoopbackPathError) -> ConfigFile {
        let path = dataDir + "/config.toml"
        let contents: String
        guard let data = FileManager.default.contents(atPath: path) else {
            if FileManager.default.fileExists(atPath: path) {
                throw .configFileInvalid(path: path, reason: "无法读取")
            }
            return ConfigFile()
        }
        guard let text = String(data: data, encoding: .utf8) else {
            throw .configFileInvalid(path: path, reason: "不是 UTF-8")
        }
        contents = text
        do {
            return try Self.parseConfig(contents)
        } catch let failure as ConfigParseFailure {
            throw .configFileInvalid(path: path, reason: failure.message)
        } catch {
            throw .configFileInvalid(path: path, reason: "无法解析")
        }
    }

    struct ConfigParseFailure: Error {
        var message: String
    }

    /// Parses the small TOML subset §14.1 needs: `[paths]` tables, dotted top-level keys, string
    /// values, `#` comments. Other sections and keys are ignored.
    static func parseConfig(_ text: String) throws -> ConfigFile {
        var result = ConfigFile()
        var section = ""
        for rawLine in text.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = stripComment(String(rawLine)).trimmingCharacters(in: .whitespaces)
            if line.isEmpty { continue }
            if line.hasPrefix("[") && line.hasSuffix("]") {
                section = String(line.dropFirst().dropLast()).trimmingCharacters(in: .whitespaces)
                continue
            }
            guard let equals = firstUnquotedEquals(in: line) else {
                throw ConfigParseFailure(message: "无法解析的行：\(line)")
            }
            let rawKey = line[..<equals].trimmingCharacters(in: .whitespaces)
            let rawValue = line[line.index(after: equals)...].trimmingCharacters(in: .whitespaces)
            let key = section.isEmpty ? rawKey : section + "." + rawKey
            guard key == "paths.socket" || key == "paths.config_dir" else { continue }
            guard let value = parseTomlString(rawValue) else {
                throw ConfigParseFailure(message: "\(key) 必须是字符串")
            }
            if key == "paths.socket" {
                result.socket = value
            } else {
                result.configDir = value
            }
        }
        return result
    }

    private static func stripComment(_ line: String) -> String {
        var inString = false
        var result = ""
        var escaped = false
        for character in line {
            if escaped {
                result.append(character)
                escaped = false
                continue
            }
            if character == "\\", inString {
                escaped = true
                result.append(character)
                continue
            }
            if character == "\"" {
                inString.toggle()
                result.append(character)
                continue
            }
            if character == "#", !inString { break }
            result.append(character)
        }
        return result
    }

    private static func firstUnquotedEquals(in line: String) -> String.Index? {
        var inString = false
        var index = line.startIndex
        while index < line.endIndex {
            let character = line[index]
            if character == "\"" { inString.toggle() }
            if character == "=", !inString { return index }
            index = line.index(after: index)
        }
        return nil
    }

    /// A basic TOML string (`"..."` with escapes). Literal strings (`'...'`) are not needed by §14.1.
    private static func parseTomlString(_ raw: String) -> String? {
        guard raw.count >= 2, raw.hasPrefix("\""), raw.hasSuffix("\"") else { return nil }
        let body = raw.dropFirst().dropLast()
        var result = ""
        var iterator = body.makeIterator()
        while let character = iterator.next() {
            guard character == "\\" else {
                result.append(character)
                continue
            }
            guard let escaped = iterator.next() else { return nil }
            switch escaped {
            case "n": result.append("\n")
            case "t": result.append("\t")
            case "r": result.append("\r")
            case "\"": result.append("\"")
            case "\\": result.append("\\")
            default: return nil
            }
        }
        return result
    }

    // MARK: - Path normalization

    /// Lexical normalization equivalent to Go's `filepath.Clean`: collapses `//`, drops `.`, and
    /// resolves `..` without touching the filesystem. The hash for the fallback directory is taken
    /// over this form, so both ends must agree on it (P-12).
    public static func normalize(_ path: String) -> String {
        guard !path.isEmpty else { return "" }
        let absolute = path.hasPrefix("/")
        var components: [Substring] = []
        for component in path.split(separator: "/", omittingEmptySubsequences: true) {
            switch component {
            case ".":
                continue
            case "..":
                if let last = components.last, last != ".." {
                    components.removeLast()
                } else if !absolute {
                    components.append(component)
                }
                continue
            default:
                components.append(component)
            }
        }
        let joined = components.joined(separator: "/")
        if absolute {
            return "/" + joined
        }
        return joined
    }
}
