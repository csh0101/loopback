import Darwin
import Foundation
import Testing
@testable import LoopbackClient

struct TokenSecurityTests {
    private func withToken(_ test: (TestSandbox, String) throws -> Void) throws {
        let sandbox = try TestSandbox()
        defer { sandbox.cleanup() }
        let path = try sandbox.makeDataDir(token: "first\n") + "/ui.token"
        try test(sandbox, path)
    }

    private func expectUnavailable(_ path: String) {
        #expect(throws: LoopbackClientError.tokenUnavailable(path: path)) {
            try LoopbackConnection.readToken(path: path)
        }
    }

    @Test func readsPrivateFileAndAtomicReplacement() throws {
        try withToken { sandbox, path in
            #expect(try LoopbackConnection.readToken(path: path) == "first")
            let replacement = String(repeating: "b", count: 4096)
            try sandbox.replaceToken(with: Data(replacement.utf8))
            #expect(try LoopbackConnection.readToken(path: path) == replacement)
        }
    }

    @Test(arguments: [4095, 4097])
    func rejectsSizeChangesWithinReadBudget(_ newSize: Int) throws {
        try withToken { sandbox, path in
            try sandbox.replaceToken(with: Data(repeating: 65, count: 4096))
            let fd = Darwin.open(path, O_RDWR)
            try #require(fd >= 0)
            defer { Darwin.close(fd) }
            var info = stat()
            try #require(fstat(fd, &info) == 0)
            try #require(ftruncate(fd, off_t(newSize)) == 0)
            #expect(throws: LoopbackClientError.tokenUnavailable(path: path)) {
                try LoopbackConnection.readTokenContents(fd: fd, observedSize: info.st_size, path: path)
            }
            #expect(lseek(fd, 0, SEEK_CUR) == min(off_t(newSize), info.st_size))
        }
    }

    @Test func rejectsSymbolicLinkDirectoryAndFIFO() throws {
        try withToken { sandbox, path in
            let link = sandbox.directory + "/link"
            try FileManager.default.createSymbolicLink(atPath: link, withDestinationPath: path)
            expectUnavailable(link)
            expectUnavailable(sandbox.dataDir)
            let fifo = sandbox.directory + "/fifo"
            try #require(mkfifo(fifo, 0o600) == 0)
            expectUnavailable(fifo)
        }
    }

    @Test(arguments: [0o644, 0o400, 0o1600])
    func requiresExactPermissions(_ mode: Int) throws {
        try withToken { _, path in
            try FileManager.default.setAttributes([.posixPermissions: mode], ofItemAtPath: path)
            expectUnavailable(path)
        }
    }

    @Test func rejectsUnexpectedOwner() throws {
        try withToken { _, path in
            #expect(throws: LoopbackClientError.tokenUnavailable(path: path)) {
                try LoopbackConnection.readToken(path: path, expectedUID: getuid() ^ 1)
            }
        }
    }

    @Test(arguments: [Data(), Data(" \n".utf8), Data([0xff]), Data(repeating: 65, count: 4097)])
    func rejectsInvalidContents(_ data: Data) throws {
        try withToken { sandbox, path in
            try sandbox.replaceToken(with: data)
            expectUnavailable(path)
        }
    }
}
