// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Vandra",
    platforms: [.macOS(.v14)],
    targets: [
        .executableTarget(name: "Vandra", path: "Sources/Vandra"),
        .testTarget(name: "VandraTests", dependencies: ["Vandra"], path: "Tests/VandraTests"),
    ],
    swiftLanguageModes: [.v5]
)
