// swift-tools-version: 6.0
// The platform-neutral core of hf_tv: the MQTT codec and client, the
// auto-op parser, the store with the freshness rules, and the text rules
// of the 75AUTO page. `swift test` runs its tests on the Mac. The tvOS app
// (project.yml) compiles the same files from Shared/.
import PackageDescription

let package = Package(
    name: "HFTVCore",
    platforms: [.macOS(.v14), .tvOS(.v17)],
    products: [.library(name: "HFTVCore", targets: ["HFTVCore"])],
    targets: [
        .target(name: "HFTVCore", path: "Shared"),
        .testTarget(name: "HFTVCoreTests", dependencies: ["HFTVCore"], path: "Tests/HFTVCoreTests"),
    ]
)
