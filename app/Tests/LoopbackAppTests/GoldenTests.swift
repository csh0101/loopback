import Foundation
import Testing
@testable import LoopbackApp
import LoopbackClient

@Suite("LoopbackApp smoke")
struct AppSmokeTests {
    @Test("app and client modules link")
    func links() {
        #expect(protocolVersion == 1)
        #expect(!AppInfo.version.isEmpty)
        let request = RequestEnvelope<HelloParams>.make(
            RPC.Hello.self, id: "1", params: HelloParams(client: HelloClient(kind: "app", version: AppInfo.version)))
        #expect(request.method == .hello)
    }
}
