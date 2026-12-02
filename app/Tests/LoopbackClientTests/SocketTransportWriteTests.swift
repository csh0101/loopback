import Foundation
import Testing

@testable import LoopbackClient

// §6.1 写路径的回归：对端消失、shutdown 之后的错误必须带着原始 errno 抛出，部分写循环要把数据写完，
// 并发写之间不能交错。c3a9093 把 `withUnsafeBytes` 里的抛错闭包改成出参变量再抛，这里锁住这些行为。

/// 读线程收集到的字节。
private final class ByteSink: @unchecked Sendable {
    private let lock = NSLock()
    private var bytes = [UInt8]()

    func append(_ slice: ArraySlice<UInt8>) {
        lock.lock()
        bytes.append(contentsOf: slice)
        lock.unlock()
    }

    var data: Data {
        lock.lock()
        defer { lock.unlock() }
        return Data(bytes)
    }

    var count: Int {
        lock.lock()
        defer { lock.unlock() }
        return bytes.count
    }
}

@Suite("§6.1 SocketTransport.write")
struct SocketTransportWriteTests {
    /// 一对已连接的 Unix domain socket：一端包成 transport，另一端留给测试。
    private func socketPair(sndbuf: Int32? = nil) throws -> (SocketTransport, Int32) {
        var fds: [Int32] = [0, 0]
        guard socketpair(AF_UNIX, SOCK_STREAM, 0, &fds) == 0 else { throw SocketTransportError.createFailed(errno: errno) }
        if let sndbuf {
            var value = sndbuf
            _ = setsockopt(fds[0], SOL_SOCKET, SO_SNDBUF, &value, socklen_t(MemoryLayout.size(ofValue: value)))
        }
        return (try SocketTransport(fileDescriptor: fds[0]), fds[1])
    }

    /// 在 `peer` 上读到 `expected` 字节（或对端关闭）为止，结果写进 `sink`；结束后 `done` 计数加一。
    private func drain(_ peer: Int32, expected: Int, into sink: ByteSink, done: DispatchSemaphore) -> Thread {
        let reader = Thread {
            defer { done.signal() }
            var buffer = [UInt8](repeating: 0, count: 64 * 1024)
            while sink.count < expected {
                let n = read(peer, &buffer, buffer.count)
                if n <= 0 { break }
                sink.append(buffer[0..<n])
            }
        }
        reader.start()
        return reader
    }

    @Test("对端已关闭：write 抛出 writeFailed(EPIPE)，错误不会被闭包改写吞掉")
    func writeAfterPeerCloseThrowsEPIPE() throws {
        let (transport, peer) = try socketPair()
        close(peer)
        defer { transport.closeFileDescriptor() }
        // 个别平台第一次写会先被本地缓冲吸收，所以最多试三次；一旦失败就必须是 EPIPE。
        var thrown: SocketTransportError?
        for _ in 0..<3 {
            do {
                try transport.write(Data("x".utf8))
            } catch let error as SocketTransportError {
                thrown = error
                break
            }
        }
        #expect(thrown == .writeFailed(errno: EPIPE))
    }

    @Test("shutdown 之后：write 报 writeFailed(EBADF)")
    func writeAfterShutdownThrowsEBADF() throws {
        let (transport, peer) = try socketPair()
        defer { close(peer) }
        transport.shutdown()
        defer { transport.closeFileDescriptor() }
        #expect(throws: SocketTransportError.writeFailed(errno: EBADF)) {
            try transport.write(Data("x".utf8))
        }
    }

    @Test("空数据：不调用 write(2)，也不报错")
    func emptyWriteIsNoop() throws {
        let (transport, peer) = try socketPair()
        defer { close(peer) }
        defer { transport.closeFileDescriptor() }
        try transport.write(Data())
        var probe: UInt8 = 0
        // 没有任何字节进入 socket：非阻塞读应报 EAGAIN（socket 本身仍是阻塞模式，所以先设 O_NONBLOCK 再查）。
        let flags = fcntl(peer, F_GETFL)
        _ = fcntl(peer, F_SETFL, flags | O_NONBLOCK)
        defer { _ = fcntl(peer, F_SETFL, flags) }
        #expect(read(peer, &probe, 1) == -1 && errno == EAGAIN)
    }

    @Test("部分写：发送缓冲缩到 4 KiB 后写 1 MiB，循环写完，对端读到的内容逐字节一致")
    func partialWritesComplete() throws {
        let (transport, peer) = try socketPair(sndbuf: 4096)
        defer { close(peer) }
        defer { transport.closeFileDescriptor() }
        let payload = Data((0..<(1 << 20)).map { UInt8(truncatingIfNeeded: ($0 &* 31) &+ 7) })
        let sink = ByteSink()
        let done = DispatchSemaphore(value: 0)
        _ = drain(peer, expected: payload.count, into: sink, done: done)
        try transport.write(payload)
        #expect(done.wait(timeout: .now() + 10) == .success, "读线程没有在 10 秒内读完")
        #expect(sink.data == payload)
    }

    @Test("并发写：两个线程各写 200 个 32 KiB 的帧，帧内部不会和另一线程的字节交错")
    func concurrentWritesDoNotInterleave() throws {
        let frameSize = 32 * 1024
        let frames = 200
        let (transport, peer) = try socketPair(sndbuf: 4096)
        defer { close(peer) }
        defer { transport.closeFileDescriptor() }
        let sink = ByteSink()
        let readersDone = DispatchSemaphore(value: 0)
        _ = drain(peer, expected: frameSize * frames * 2, into: sink, done: readersDone)
        let writersDone = DispatchSemaphore(value: 0)
        var failures = [SocketTransportError]()
        let failuresLock = NSLock()
        let writers = [UInt8(0xAA), UInt8(0x55)].map { byte in
            Thread {
                defer { writersDone.signal() }
                let frame = Data(repeating: byte, count: frameSize)
                for _ in 0..<frames {
                    do {
                        try transport.write(frame)
                    } catch let error as SocketTransportError {
                        failuresLock.lock()
                        failures.append(error)
                        failuresLock.unlock()
                        return
                    } catch {
                        return
                    }
                }
            }
        }
        for writer in writers { writer.start() }
        #expect(writersDone.wait(timeout: .now() + 10) == .success, "第一个写线程没有结束")
        #expect(writersDone.wait(timeout: .now() + 10) == .success, "第二个写线程没有结束")
        #expect(readersDone.wait(timeout: .now() + 10) == .success, "读线程没有读完")
        #expect(failures.isEmpty, "写线程报错：\(failures)")
        let stream = sink.data
        #expect(stream.count == frameSize * frames * 2)
        // 每个写调用在锁内一次完成，所以按帧长切块后每块只能含有一种字节；中途交错会出现混合的块。
        var mixed = 0
        var offset = 0
        while offset + frameSize <= stream.count {
            let frame = stream[offset..<(offset + frameSize)]
            if frame.first != frame.last { mixed += 1 }
            offset += frameSize
        }
        #expect(mixed == 0, "\(mixed) 个块里混进了两个线程的字节")
    }
}
