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

    /// shutdown and close synchronize descriptor state; close also waits for any writer.
    private let closeLock = NSLock()
    private let writeLock = NSLock()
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
        var enabled: Int32 = 1
        guard setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &enabled, socklen_t(MemoryLayout.size(ofValue: enabled))) == 0 else {
            let code = errno
            close(fd)
            throw .createFailed(errno: code)
        }
        // A peer that stops draining must not hold the serial writer indefinitely.
        var sendTimeout = timeval(tv_sec: 30, tv_usec: 0)
        guard setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &sendTimeout, socklen_t(MemoryLayout.size(ofValue: sendTimeout))) == 0 else {
            let code = errno
            close(fd)
            throw .createFailed(errno: code)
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
    /// A writer holds the descriptor until it finishes. shutdown can still wake a blocked write.
    public func write(_ data: Data) throws(SocketTransportError) {
        writeLock.lock()
        defer { writeLock.unlock() }
        guard !isClosed else { throw .writeFailed(errno: EBADF) }
        var writeError: SocketTransportError?
        data.withUnsafeBytes { (buffer: UnsafeRawBufferPointer) in
            guard let base = buffer.baseAddress else { return }
            var offset = 0
            while offset < buffer.count {
                let written = Darwin.write(fileDescriptor, base.advanced(by: offset), buffer.count - offset)
                if written < 0 {
                    if errno == EINTR { continue }
                    writeError = .writeFailed(errno: errno)
                    return
                }
                if written == 0 {
                    writeError = .writeFailed(errno: EPIPE)
                    return
                }
                offset += written
            }
        }
        if let writeError { throw writeError }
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
        if shuttingDown || closed {
            closeLock.unlock()
            return
        }
        shuttingDown = true
        Darwin.shutdown(fileDescriptor, SHUT_RDWR)
        closeLock.unlock()
    }

    /// Closes the descriptor once. Call only when no thread is reading it.
    public func closeFileDescriptor() {
        shutdown()
        writeLock.lock()
        defer { writeLock.unlock() }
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
                guard newline <= maxLineBytes else { throw LineTooLong(limit: maxLineBytes) }
                let line = Data(buffer[..<newline])
                buffer.removeFirst(newline + 1)
                scanIndex = 0
                return line
            }
            if buffer.count > maxLineBytes { throw LineTooLong(limit: maxLineBytes) }
            let chunk = try readChunk()
            if chunk.isEmpty {
                guard buffer.isEmpty else { throw RPCChannelError.malformedLine("unterminated NDJSON frame") }
                return nil
            }
            scanIndex = buffer.count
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
