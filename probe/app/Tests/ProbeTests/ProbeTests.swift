import Testing
@testable import ProbeLib
@Test func socketPathLimit() {
  #expect(ProbeLib.socketPathFits("/tmp/x.sock"))
  #expect(!ProbeLib.socketPathFits(String(repeating: "a", count: 104)))
}
