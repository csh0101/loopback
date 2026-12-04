// swift-tools-version:6.0
import PackageDescription

let package = Package(
    name: "Loopback",
    platforms: [.macOS(.v14)],
    products: [
        .library(name: "LoopbackClient", targets: ["LoopbackClient"]),
        .executable(name: "LoopbackApp", targets: ["LoopbackApp"]),
    ],
    targets: [
        .target(name: "LoopbackClient"),
        .executableTarget(name: "LoopbackApp", dependencies: ["LoopbackClient"], resources: [.copy("Resources/Brand")]),
        .testTarget(name: "LoopbackClientTests", dependencies: ["LoopbackClient"]),
        .testTarget(name: "LoopbackAppTests", dependencies: ["LoopbackApp"]),
    ]
)
