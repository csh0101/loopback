import Foundation
import CryptoKit

/// SPEC §14.1 static paths shared by the App and the CLI.
///
/// The Go implementation (`server/internal/config`, P04) is the source of truth; this Swift copy
/// must agree with it on the golden samples in `server/testdata/paths` (P-12). The Swift side is
/// verified against both sets of P04 fixtures.
public struct LoopbackPaths: Sendable, Equatable {
    /// `paths.data_dir`
    public var dataDir: String
    /// `paths.socket`
    public var socketPath: String
    public var socketFallback = false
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
    case inaccessible
    case notADirectory
    case symlink
    case notOwnedByUser
    case insecurePermissions
}

/// SPEC §14.1 config errors. The server reports these as a degraded service (§16 F8); the App shows
/// the concrete reason and must not guess a different location.
public enum LoopbackPathError: Error, Equatable, Sendable {
    case configDirNotAbsolute(String)
    case dataDirNotAbsolute(String)
    case explicitSocketPathNotAbsolute(String)
    case explicitSocketPathTooLong(path: String, bytes: Int, limit: Int)
    case fallbackDirectoryInvalid(path: String, problem: FallbackDirectoryProblem)
    case configFileInvalid(path: String, reason: String)

    /// A short Chinese sentence for the App banner (§16 F8).
    public var message: String {
        switch self {
        case .configDirNotAbsolute(let path):
            "配置错误：配置目录必须是绝对路径（\(path)）"
        case .dataDirNotAbsolute(let path):
            "配置错误：数据目录必须是绝对路径（\(path)）"
        case .explicitSocketPathNotAbsolute(let path):
            "配置错误：socket 路径必须是绝对路径（\(path)）"
        case .explicitSocketPathTooLong(let path, let bytes, let limit):
            "配置错误：socket 路径超过 \(limit) 字节（\(path) 有 \(bytes) 字节）"
        case .fallbackDirectoryInvalid(let path, let problem):
            switch problem {
            case .inaccessible: "配置错误：无法检查回退目录（\(path)）"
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
        public var inaccessible = false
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
            var result = Status(exists: false, isDirectory: false, isSymbolicLink: false, ownerUID: 0, mode: 0)
            result.inaccessible = errno != ENOENT
            return result
        }
        return Status(
            exists: true,
            isDirectory: (info.st_mode & S_IFMT) == S_IFDIR,
            isSymbolicLink: (info.st_mode & S_IFMT) == S_IFLNK,
            ownerUID: info.st_uid,
            mode: UInt16(info.st_mode & 0o7777)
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

/// AM-003: ResolvePaths uses only environment and defaults. The service validates TOML.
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
        let home = environment.homeDirectory
        let rawData = environment.dataDir ?? ""
        guard !rawData.isEmpty || home.utf8.first == 47 else { throw .dataDirNotAbsolute(home) }
        let data = rawData.isEmpty ? home + "/Library/Application Support/Loopback" : rawData
        guard data.utf8.first == 47 else { throw .dataDirNotAbsolute(data) }
        let dataDir = Self.normalize(data)
        let rawConfig = environment.configDir ?? ""
        guard !rawConfig.isEmpty || home.utf8.first == 47 else { throw .configDirNotAbsolute(home) }
        let config = rawConfig.isEmpty ? home + "/.config/loopback" : rawConfig
        guard config.utf8.first == 47 else { throw .configDirNotAbsolute(config) }
        let explicitSocket = environment.socket
        var fallback = false
        let socketPath: String
        if let explicit = explicitSocket, !explicit.isEmpty {
            guard explicit.utf8.first == 47 else { throw .explicitSocketPathNotAbsolute(explicit) }
            let normalized = Self.normalize(explicit)
            let bytes = normalized.utf8.count
            guard bytes <= Self.maximumSocketPathBytes else {
                throw .explicitSocketPathTooLong(
                    path: normalized,
                    bytes: bytes,
                    limit: Self.maximumSocketPathBytes
                )
            }
            socketPath = normalized
        } else {
            let candidate = Self.normalize(dataDir + "/run/loopbackd.sock")
            if candidate.utf8.count > Self.maximumSocketPathBytes {
                fallback = true
                socketPath = fallbackSocketPath(dataDir: dataDir)
            } else {
                socketPath = candidate
            }
        }

        var paths = LoopbackPaths(
            dataDir: dataDir,
            socketPath: socketPath,
            uiTokenPath: Self.normalize(dataDir + "/ui.token"),
            configDir: role == .cli ? Self.normalize(config) : nil,
            diagnosticSocketPath: "/tmp/loopback-\(environment.effectiveUserID)-diag/d.sock"
        )
        paths.socketFallback = fallback
        return paths
    }

    /// `/tmp/loopback-<uid>-<hex8(sha256(data_dir))>/s.sock` (§14.1).
    public func fallbackSocketPath(dataDir: String) -> String {
        let digest = SHA256.hash(data: Data(dataDir.utf8))
        let hex = digest.map { String(format: "%02x", $0) }.joined().prefix(8)
        let directory = "/tmp/loopback-\(environment.effectiveUserID)-\(hex)"

        return directory + "/s.sock"
    }

    /// Validate the fallback directory separately from pure path resolution.
    public func checkSocketDir(_ directory: String, create: Bool = false) throws(LoopbackPathError) {
        guard directory.utf8.first == 47, directory.utf8.elementsEqual(Self.normalize(directory).utf8) else {
            throw .fallbackDirectoryInvalid(path: directory, problem: .notADirectory)
        }
        var status = files.lstat(directory)
        if create, !status.exists, !status.inaccessible {
            if mkdir(directory, 0o700) == 0 {
                let fd = open(directory, O_DIRECTORY | O_NOFOLLOW | O_RDONLY | O_CLOEXEC)
                guard fd >= 0 else { throw .fallbackDirectoryInvalid(path: directory, problem: .notADirectory) }
                defer { close(fd) }
                guard fchmod(fd, 0o700) == 0 else {
                    throw .fallbackDirectoryInvalid(path: directory, problem: .insecurePermissions)
                }
            } else if errno != EEXIST {
                throw .fallbackDirectoryInvalid(path: directory, problem: .notADirectory)
            }
            status = files.lstat(directory)
        }
        if status.inaccessible { throw .fallbackDirectoryInvalid(path: directory, problem: .inaccessible) }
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
        } else if create { throw .fallbackDirectoryInvalid(path: directory, problem: .notADirectory) }
    }

    // MARK: - Path normalization

    /// Lexical normalization equivalent to Go's `filepath.Clean`: collapses `//`, drops `.`, and
    /// resolves `..` without touching the filesystem. The hash for the fallback directory is taken
    /// over this form, so both ends must agree on it (P-12).
    public static func normalize(_ path: String) -> String {
        guard !path.isEmpty else { return "." }
        let absolute = path.utf8.first == 47
        var components: [String] = []
        for bytes in path.utf8.split(separator: 47) {
            let component = String(decoding: bytes, as: UTF8.self)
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
        return joined.isEmpty ? "." : joined
    }
}
