import Foundation
import Testing
import CryptoKit

@testable import LoopbackClient

// SPEC §14.1 path resolution, Swift side (P-12). The Go implementation is the source of truth; the
// double-end golden comparison is added by review once P04's `server/testdata/paths` is merged
// (PACKAGES P06 notes). Until then these tests encode §14.1 directly.

private func environment(
    dataDir: String? = nil,
    socket: String? = nil,
    configDir: String? = nil,
    home: String = "/Users/tester",
    uid: UInt32 = 501
) -> LoopbackPathEnvironment {
    LoopbackPathEnvironment(
        dataDir: dataDir,
        socket: socket,
        configDir: configDir,
        homeDirectory: home,
        effectiveUserID: uid
    )
}

private func fallbackDirectory(for dataDir: String, uid: UInt32) -> String {
    let digest = SHA256.hash(data: Data(dataDir.utf8))
    let hex = digest.map { String(format: "%02x", $0) }.joined().prefix(8)
    return "/tmp/loopback-\(uid)-\(hex)"
}

@Suite("P-12 路径解析（Swift）")
struct PathResolutionTests {
    @Test("P-12: 默认路径与环境变量")
    func defaults() throws {
        let paths = try LoopbackPathResolver(environment: environment()).resolve(for: .app)
        #expect(paths.dataDir == "/Users/tester/Library/Application Support/Loopback")
        #expect(paths.socketPath == "/Users/tester/Library/Application Support/Loopback/run/loopbackd.sock")
        #expect(paths.uiTokenPath == "/Users/tester/Library/Application Support/Loopback/ui.token")
        #expect(paths.configDir == nil)
        #expect(paths.diagnosticSocketPath == "/tmp/loopback-501-diag/d.sock")

        let cli = try LoopbackPathResolver(environment: environment()).resolve(for: .cli)
        #expect(cli.configDir == "/Users/tester/.config/loopback")

        let overridden = try LoopbackPathResolver(
            environment: environment(
                dataDir: "/data/loopback",
                socket: "/data/loopback/custom.sock",
                configDir: "/data/config"
            )
        ).resolve(for: .cli)
        #expect(overridden.dataDir == "/data/loopback")
        #expect(overridden.socketPath == "/data/loopback/custom.sock")
        #expect(overridden.configDir == "/data/config")
    }

    @Test("P-12: 相对 data_dir 是配置错误")
    func relativeDataDir() {
        #expect(throws: LoopbackPathError.dataDirNotAbsolute("relative/dir")) {
            try LoopbackPathResolver(environment: environment(dataDir: "relative/dir")).resolve()
        }
    }

    @Test("P-12: 长 data_dir 回退到带哈希的目录，不同目录得到不同 socket")
    func longDataDirFallback() throws {
        let firstDir = "/tmp/" + String(repeating: "a", count: 100)
        let secondDir = "/tmp/" + String(repeating: "b", count: 100)
        let first = try LoopbackPathResolver(environment: environment(dataDir: firstDir)).resolve()
        let second = try LoopbackPathResolver(environment: environment(dataDir: secondDir)).resolve()

        #expect(first.socketPath == fallbackDirectory(for: firstDir, uid: 501) + "/s.sock")
        #expect(second.socketPath == fallbackDirectory(for: secondDir, uid: 501) + "/s.sock")
        #expect(first.socketPath != second.socketPath)
        #expect(first.uiTokenPath == firstDir + "/ui.token")
    }

    @Test("P-12: 路径含非 ASCII 字符时按 UTF-8 字节数判断是否回退")
    func nonASCIIPaths() throws {
        // 20 × 3 bytes + "/tmp/" = 65 bytes, plus "/run/loopbackd.sock" (19) stays under 103.
        let shortDir = "/tmp/" + String(repeating: "回", count: 20)
        let shortPaths = try LoopbackPathResolver(environment: environment(dataDir: shortDir)).resolve()
        #expect(shortPaths.socketPath == shortDir + "/run/loopbackd.sock")

        // 30 × 3 bytes + 5 = 95 bytes, plus 19 bytes exceeds the 103-byte limit.
        let longDir = "/tmp/" + String(repeating: "环", count: 30)
        let longPaths = try LoopbackPathResolver(environment: environment(dataDir: longDir)).resolve()
        #expect(longPaths.socketPath == fallbackDirectory(for: longDir, uid: 501) + "/s.sock")
    }

    @Test("P-12: 显式指定的相对 socket 路径是配置错误")
    func explicitSocketNotAbsolute() {
        #expect(throws: LoopbackPathError.explicitSocketPathNotAbsolute("run/s.sock")) {
            try LoopbackPathResolver(environment: environment(socket: "run/s.sock")).resolve()
        }
    }

    @Test("P-12: 显式指定的超长 socket 路径是配置错误")
    func explicitSocketTooLong() {
        let tooLong = "/tmp/" + String(repeating: "s", count: 120)
        #expect(throws: LoopbackPathError.explicitSocketPathTooLong(path: tooLong, bytes: tooLong.utf8.count, limit: 103)) {
            try LoopbackPathResolver(environment: environment(socket: tooLong)).resolve()
        }
    }

    @Test("P-12: 回退目录的属主、权限与符号链接校验")
    func fallbackDirectoryValidation() throws {
        // A real directory is owned by the running user, so the accepted case uses our own uid; the
        // ownership-mismatch case is simulated through the injectable probe.
        let uid = geteuid()
        let dataDir = "/tmp/" + String(repeating: "c", count: 100)
        let directory = fallbackDirectory(for: dataDir, uid: uid)
        let env = environment(dataDir: dataDir, uid: uid)

        try? FileManager.default.removeItem(atPath: directory)
        defer { try? FileManager.default.removeItem(atPath: directory) }

        // A correctly owned 0700 directory is accepted.
        try FileManager.default.createDirectory(atPath: directory, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
        #expect(try LoopbackPathResolver(environment: env).resolve().socketPath == directory + "/s.sock")

        // 0755 is too permissive.
        try FileManager.default.setAttributes([.posixPermissions: 0o755], ofItemAtPath: directory)
        #expect(throws: LoopbackPathError.fallbackDirectoryInvalid(path: directory, problem: .insecurePermissions)) {
            try LoopbackPathResolver(environment: env).resolve()
        }

        // A symlink is rejected.
        try FileManager.default.removeItem(atPath: directory)
        let target = directory + "-target"
        try FileManager.default.createDirectory(atPath: target, withIntermediateDirectories: false, attributes: [.posixPermissions: 0o700])
        defer { try? FileManager.default.removeItem(atPath: target) }
        try FileManager.default.createSymbolicLink(atPath: directory, withDestinationPath: target)
        #expect(throws: LoopbackPathError.fallbackDirectoryInvalid(path: directory, problem: .symlink)) {
            try LoopbackPathResolver(environment: env).resolve()
        }
        try FileManager.default.removeItem(atPath: directory)

        // A regular file is not a directory.
        try Data("x".utf8).write(to: URL(fileURLWithPath: directory))
        #expect(throws: LoopbackPathError.fallbackDirectoryInvalid(path: directory, problem: .notADirectory)) {
            try LoopbackPathResolver(environment: env).resolve()
        }
        try FileManager.default.removeItem(atPath: directory)

        // Ownership mismatch is simulated through the injectable probe.
        let probe = FileProbe { _ in
            FileProbe.Status(exists: true, isDirectory: true, isSymbolicLink: false, ownerUID: uid + 1, mode: 0o700)
        }
        #expect(throws: LoopbackPathError.fallbackDirectoryInvalid(path: directory, problem: .notOwnedByUser)) {
            try LoopbackPathResolver(environment: env, files: probe).resolve()
        }
    }

    @Test("P-12: config.toml 的 paths.socket，环境变量优先")
    func configFile() throws {
        let sandbox = try TestSandbox()
        defer { sandbox.cleanup() }
        let dataDir = try sandbox.makeDataDir()
        try Data("[paths]\nsocket = \"/tmp/from-config.sock\"\n".utf8)
            .write(to: URL(fileURLWithPath: dataDir + "/config.toml"))

        let fromConfig = try LoopbackPathResolver(environment: environment(dataDir: dataDir)).resolve()
        #expect(fromConfig.socketPath == "/tmp/from-config.sock")

        // Dotted key form.
        try Data("paths.socket = \"/tmp/dotted.sock\" # comment\n".utf8)
            .write(to: URL(fileURLWithPath: dataDir + "/config.toml"))
        #expect(try LoopbackPathResolver(environment: environment(dataDir: dataDir)).resolve().socketPath == "/tmp/dotted.sock")

        // Environment wins over the file (§14.1 priority).
        #expect(
            try LoopbackPathResolver(environment: environment(dataDir: dataDir, socket: "/tmp/env.sock"))
                .resolve().socketPath == "/tmp/env.sock"
        )

        // A non-string value is a configuration error.
        try Data("[paths]\nsocket = 42\n".utf8).write(to: URL(fileURLWithPath: dataDir + "/config.toml"))
        do {
            _ = try LoopbackPathResolver(environment: environment(dataDir: dataDir)).resolve()
            Issue.record("期望 config.toml 解析失败")
        } catch let error as LoopbackPathError {
            guard case .configFileInvalid = error else {
                Issue.record("期望 configFileInvalid，实际为 \(error)")
                return
            }
        }
    }

    @Test("P-12: 路径规范化与 Go 的 filepath.Clean 一致")
    func normalization() {
        #expect(LoopbackPathResolver.normalize("/a//b/./c/../d") == "/a/b/d")
        #expect(LoopbackPathResolver.normalize("/a/b/") == "/a/b")
        #expect(LoopbackPathResolver.normalize("/") == "/")
        #expect(LoopbackPathResolver.normalize("a/./b") == "a/b")
        #expect(LoopbackPathResolver.normalize("/../a") == "/a")
        #expect(LoopbackPathResolver.normalize("../a") == "../a")
        #expect(LoopbackPathResolver.normalize("/Users/回环/Data") == "/Users/回环/Data")
    }
}
