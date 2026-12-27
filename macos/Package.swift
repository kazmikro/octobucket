// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Octobucket",
    defaultLocalization: "en",
    platforms: [.macOS(.v14)],
    products: [
        .executable(name: "Octobucket", targets: ["Octobucket"])
    ],
    targets: [
        // JSON-RPC with octod and the octod child process; knows no method but
        // the lifecycle ones (hello, lock.state, shutdown).
        .target(name: "OctoRPC"),
        // The client's models and Api, the single place that names backend methods.
        .target(name: "OctoKit", dependencies: ["OctoRPC"]),
        .executableTarget(name: "Octobucket", dependencies: ["OctoKit"]),
        .testTarget(name: "OctoRPCTests", dependencies: ["OctoRPC"]),
        .testTarget(name: "OctoKitTests", dependencies: ["OctoKit"]),
    ]
)
