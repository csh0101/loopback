// swift-tools-version:6.0
import PackageDescription
let package = Package(
  name: "ProbeApp",
  platforms: [.macOS(.v14)],
  targets: [
    .target(name: "ProbeLib"),
    .executableTarget(name: "ProbeApp", dependencies: ["ProbeLib"]),
    .testTarget(name: "ProbeTests", dependencies: ["ProbeLib"]),
  ]
)
