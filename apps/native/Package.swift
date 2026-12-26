// swift-tools-version:6.0
import PackageDescription

// OperatorCore is Foundation-only and builds and tests on Linux.
// OperatorUI and OperatorMac are Apple-only; on Linux their sources compile to nothing.
let package = Package(
    name: "OperatorNative",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "OperatorCore", targets: ["OperatorCore"]),
        .library(name: "OperatorUI", targets: ["OperatorUI"]),
        .library(name: "OperatorActivity", targets: ["OperatorActivity"]),
        .executable(name: "OperatorMac", targets: ["OperatorMac"]),
    ],
    dependencies: [
        // Pinned: 1.99.x is the 2.0 API (no getTerminal; TerminalViewDelegate as read in Sources/OperatorUI/TerminalPane.swift).
        .package(url: "https://github.com/migueldeicaza/SwiftTerm.git", exact: "1.99.5"),
    ],
    targets: [
        .target(name: "OperatorCore"),
        // The Live Activity's attributes: shared by OperatorUI and the iOS widget extension, which needs nothing else.
        .target(name: "OperatorActivity"),
        .target(
            name: "OperatorUI",
            dependencies: [
                "OperatorCore",
                "OperatorActivity",
                .product(name: "SwiftTerm", package: "SwiftTerm", condition: .when(platforms: [.iOS, .macOS])),
            ],
            swiftSettings: [.swiftLanguageMode(.v5)]
        ),
        .executableTarget(
            name: "OperatorMac",
            dependencies: ["OperatorUI", "OperatorCore"],
            swiftSettings: [.swiftLanguageMode(.v5)]
        ),
        .testTarget(
            name: "OperatorCoreTests",
            dependencies: ["OperatorCore"]
        ),
        .testTarget(
            name: "OperatorUITests",
            dependencies: ["OperatorUI"]
        ),
        // Against a real page; every test skips unless OP_PAGE_LINK is set. scripts/integration.sh sets one up.
        .testTarget(
            name: "IntegrationTests",
            dependencies: ["OperatorCore"]
        ),
    ]
)
