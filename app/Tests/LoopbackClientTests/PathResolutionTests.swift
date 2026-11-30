import Foundation
import Testing
@testable import LoopbackClient

private struct PathCase: Decodable {
    struct Expected: Decodable {
        let data_dir, socket, ui_token, config_dir: String
        let socket_fallback: Bool
    }
    let env: [String: String]
    let home: String
    let uid: UInt32
    let expect: Expected?
    let expect_error: String?
}

private struct SocketDirCase: Decodable {
    let setup: String
    let expect_error: String?
}

private func samples(_ directory: String) throws -> [URL] {
    let root = Fixtures.repositoryRoot.appendingPathComponent("server/testdata/paths")
    let files = try FileManager.default.contentsOfDirectory(at: root.appendingPathComponent(directory),
                                                           includingPropertiesForKeys: nil)
        .filter { $0.pathExtension == "json" }
    try #require(!files.isEmpty)
    return files
}

private extension LoopbackPathError {
    var key: String {
        switch self {
        case .dataDirNotAbsolute: "paths.data_dir"
        case .configDirNotAbsolute: "paths.config_dir"
        case .explicitSocketPathTooLong, .explicitSocketPathNotAbsolute, .fallbackDirectoryInvalid: "paths.socket"
        case .configFileInvalid: "config.toml"
        }
    }
}

@Test("P-12 Go PathCase")
func pathGoldens() throws {
    for file in try samples("") {
        let c = try JSONDecoder().decode(PathCase.self, from: Data(contentsOf: file))
        let env = LoopbackPathEnvironment(dataDir: c.env["LOOPBACK_DATA_DIR"], socket: c.env["LOOPBACK_SOCKET"],
                                          configDir: c.env["LOOPBACK_CONFIG_DIR"], homeDirectory: c.home, effectiveUserID: c.uid)
        do {
            let paths = try LoopbackPathResolver(environment: env).resolve(for: .cli)
            let expected = try #require(c.expect)
            for (actual, wanted) in [(paths.dataDir, expected.data_dir), (paths.socketPath, expected.socket),
                                     (paths.uiTokenPath, expected.ui_token), (paths.configDir ?? "", expected.config_dir)] {
                #expect(actual.utf8.elementsEqual(wanted.utf8), "\(file.lastPathComponent)")
            }
            #expect(paths.socketFallback == expected.socket_fallback)
        } catch let error as LoopbackPathError {
            #expect(error.key == c.expect_error, "\(file.lastPathComponent)")
        }
    }
}

@Test("P-12 Go SocketDirCase")
func socketDirectoryGoldens() throws {
    for file in try samples("socket_dir") {
        let c = try JSONDecoder().decode(SocketDirCase.self, from: Data(contentsOf: file))
        let sandbox = try TestSandbox()
        defer { sandbox.cleanup() }
        let dir = sandbox.directory + "/socket"
        let target = sandbox.directory + "/target"
        var uid = geteuid()
        switch c.setup {
        case "missing": break
        case "owner_mismatch":
            try #require(mkdir(dir, 0o700) == 0)
            uid += 1
        case "symlink", "dangling_symlink":
            if c.setup == "symlink" { try #require(mkdir(target, 0o700) == 0) }
            try #require(symlink(target, dir) == 0)
        case "file":
            try Data().write(to: URL(fileURLWithPath: dir))
            try #require(chmod(dir, 0o600) == 0)
        default:
            try #require(c.setup.hasPrefix("mode_"))
            let mode = try #require(mode_t(c.setup.dropFirst(5), radix: 8))
            try #require(mkdir(dir, 0o700) == 0)
            try #require(chmod(dir, mode) == 0)
        }
        let resolver = LoopbackPathResolver(environment: .init(homeDirectory: "", effectiveUserID: uid))
        do {
            try resolver.checkSocketDir(dir, create: true)
            #expect(c.expect_error == nil, "\(file.lastPathComponent)")
            var st = stat()
            try #require(lstat(dir, &st) == 0)
            #expect(st.st_mode & 0o7777 == 0o700 && st.st_uid == uid)
        } catch let error as LoopbackPathError {
            #expect(error.key == c.expect_error, "\(file.lastPathComponent)")
        }
    }
}

@Test("AM-003 路径解析不读取 TOML")
func ignoresConfigPaths() throws {
    let sandbox = try TestSandbox()
    defer { sandbox.cleanup() }
    let dir = try sandbox.makeDataDir()
    try Data("[paths]\nsocket = '/wrong'".utf8).write(to: URL(fileURLWithPath: dir + "/config.toml"))
    let paths = try LoopbackPathResolver(environment: .init(dataDir: dir, homeDirectory: dir, effectiveUserID: geteuid())).resolve()
    #expect(paths.socketPath == dir + "/run/loopbackd.sock")
}
