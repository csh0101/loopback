import Foundation

/// Low-level failures of the Unix-domain transport (SPEC §6.1). Each carries the raw `errno` so the
/// caller can tell "service not running" from "peer disappeared".
public enum SocketTransportError: Error, Equatable, Sendable {
    case socketPathTooLong(bytes: Int)
    case createFailed(errno: Int32)
    case connectFailed(path: String, errno: Int32)
    case peerCredentialsFailed(errno: Int32)
    case writeFailed(errno: Int32)
    case readFailed(errno: Int32)

    /// `ENOENT` / `ECONNREFUSED` mean the service is not running (§11.2), not a protocol failure.
    public var isServiceNotRunning: Bool {
        switch self {
        case .connectFailed(_, let code):
            code == ENOENT || code == ECONNREFUSED || code == ENOTSOCK
        default:
            false
        }
    }
}

/// A blocking Unix-domain stream socket (SPEC §6.1). Reads and writes happen on the calling thread;
/// `RPCChannel` runs the read loop on its own thread and calls `shutdown()` to break it.
public final class SocketTransport: @unchecked Sendable {
    public let fileDescriptor: Int32
    /// The peer's uid, read with `getpeereid(2)` right after connecting (§6.1).
    public let peerUID: UInt32
    /// The peer's gid; kept for diagnostics.
    public let peerGID: UInt32

    /// Guards `closed`/`shuttingDown` and the write side, so a descriptor is never reused by another
    /// socket while a write is in flight.
    private let closeLock = NSLock()
    private var closed = false
    private var shuttingDown = false

    /// Wraps an accepted or connected fd. Reads `getpeereid` immediately.
    public init(fileDescriptor fd: Int32) throws(SocketTransportError) {
        var uid: uid_t = 0
        var gid: gid_t = 0
        guard getpeereid(fd, &uid, &gid) == 0 else {
            let code = errno
            close(fd)
            throw .peerCredentialsFailed(errno: code)
        }
        self.fileDescriptor = fd
        self.peerUID = uid
        self.peerGID = gid
    }

    deinit {
        shutdown()
        closeFileDescriptor()
    }

    /// Connects to a Unix-domain stream socket at `path` (§6.1: NDJSON over a Unix socket).
    public static func connect(path: String) throws(SocketTransportError) -> SocketTransport {
        let bytes = Array(path.utf8)
        let capacity = MemoryLayout.size(ofValue: sockaddr_un().sun_path)
        guard bytes.count < capacity else {
            throw .socketPathTooLong(bytes: bytes.count)
        }

        let fd = socket(AF_UNIX, SOCK_STREAM, 0)
        guard fd >= 0 else { throw .createFailed(errno: errno) }
        _ = fcntl(fd, F_SETFD, FD_CLOEXEC)

        var address = sockaddr_un()
        address.sun_family = sa_family_t(AF_UNIX)
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        withUnsafeMutablePointer(to: &address.sun_path) { pointer in
            pointer.withMemoryRebound(to: CChar.self, capacity: capacity) { destination in
                for (index, byte) in bytes.enumerated() {
                    destination[index] = CChar(bitPattern: byte)
                }
                destination[bytes.count] = 0
            }
        }

        var mutableAddress = address
        let result = withUnsafePointer(to: &mutableAddress) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) { sockaddrPointer in
                Darwin.connect(fd, sockaddrPointer, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        guard result == 0 else {
            let code = errno
            close(fd)
            throw .connectFailed(path: path, errno: code)
        }
        do {
            return try SocketTransport(fileDescriptor: fd)
        } catch {
            throw error
        }
    }

    /// Writes every byte of `data`. A partial write is completed before returning.
    ///
    /// The closed-check and the write happen under `closeLock`: closing a descriptor from another
    /// thread can otherwise hand the same number to a new socket, and the write would land on it.
    public func write(_ data: Data) throws(SocketTransportError) {
        closeLock.lock()
        defer { closeLock.unlock() }
        guard !closed else { throw .writeFailed(errno: EBADF) }
        try data.withUnsafeBytes { (buffer: UnsafeRawBufferPointer) throws(SocketTransportError) in
            guard let base = buffer.baseAddress else { return }
            var offset = 0
            while offset < buffer.count {
                let written = Darwin.write(fileDescriptor, base.advanced(by: offset), buffer.count - offset)
                if written < 0 {
                    if errno == EINTR { continue }
                    throw .writeFailed(errno: errno)
                }
                if written == 0 { throw .writeFailed(errno: EPIPE) }
                offset += written
            }
        }
    }

    /// One `read(2)`; returns 0 at end of file and throws for real errors.
    public func readChunk(into buffer: UnsafeMutableRawPointer, count: Int) throws(SocketTransportError) -> Int {
        while true {
            let result = Darwin.read(fileDescriptor, buffer, count)
            if result < 0 {
                if errno == EINTR { continue }
                throw .readFailed(errno: errno)
            }
            return result
        }
    }

    /// Wakes a blocked `read` by shutting the socket down. The descriptor itself stays open until
    /// `closeFileDescriptor()`, which only the thread that owns the read loop (or `deinit`) may call:
    /// closing it under a reader lets the number be reused and the reader steal another socket's data.
    public func shutdown() {
        closeLock.lock()
        if shuttingDown {
            closeLock.unlock()
            return
        }
        shuttingDown = true
        closeLock.unlock()
        Darwin.shutdown(fileDescriptor, SHUT_RDWR)
    }

    /// Closes the descriptor once. Call only when no thread is reading it.
    public func closeFileDescriptor() {
        closeLock.lock()
        guard !closed else {
            closeLock.unlock()
            return
        }
        closed = true
        closeLock.unlock()
        close(fileDescriptor)
    }

    /// True once the transport can no longer be used (shutdown requested or descriptor closed).
    public var isClosed: Bool {
        closeLock.lock()
        defer { closeLock.unlock() }
        return closed || shuttingDown
    }
}

/// Reads NDJSON lines from a transport (SPEC §6.1). A line longer than `maxLineBytes` fails with
/// `lineTooLong` and the caller must drop the connection.
public final class LineReader {
    public struct LineTooLong: Error, Equatable, Sendable {
        public var limit: Int
    }

    private let transport: SocketTransport
    private let maxLineBytes: Int
    private var buffer: [UInt8] = []
    private var scanIndex = 0

    public init(transport: SocketTransport, maxLineBytes: Int) {
        self.transport = transport
        self.maxLineBytes = maxLineBytes
    }

    /// Returns the next line without its terminating `\n`, or nil at a clean end of file.
    public func readLine() throws -> Data? {
        while true {
            if let newline = buffer[scanIndex...].firstIndex(of: 0x0A) {
                let line = Array(buffer[scanIndex..<newline])
                buffer.removeFirst(newline + 1)
                scanIndex = 0
                if line.count > maxLineBytes { throw LineTooLong(limit: maxLineBytes) }
                return Data(line)
            }
            if buffer.count - scanIndex > maxLineBytes { throw LineTooLong(limit: maxLineBytes) }
            let chunk = try readChunk()
            if chunk.isEmpty {
                // End of file: a trailing partial line is returned once, then nil.
                if scanIndex >= buffer.count { return nil }
                let rest = Array(buffer[scanIndex...])
                buffer.removeAll(keepingCapacity: false)
                scanIndex = 0
                return Data(rest)
            }
            if scanIndex > 0 {
                buffer.removeFirst(scanIndex)
                scanIndex = 0
            }
            buffer.append(contentsOf: chunk)
        }
    }

    private func readChunk() throws -> [UInt8] {
        var chunk = [UInt8](repeating: 0, count: 64 * 1024)
        let count = try chunk.withUnsafeMutableBytes { pointer -> Int in
            try transport.readChunk(into: pointer.baseAddress!, count: pointer.count)
        }
        if count == 0 { return [] }
        return Array(chunk[0..<count])
    }
}
