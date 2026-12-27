import Foundation
import Testing
import OctoRPC
@testable import OctoKit

let octodPath = ProcessInfo.processInfo.environment["OCTOD_PATH"]

/// A debug backend with one connection of the test kind addressed by paths,
/// whose root is a temporary folder.
@MainActor
final class PathsStand {
    let backend: BackendProcess
    let api: Api
    let root: URL
    private(set) var connectionId = ""

    init(env extra: [String: String] = [:]) {
        let tmp = FileManager.default.temporaryDirectory.appending(path: "octokit-\(UUID().uuidString)")
        root = tmp.appending(path: "root")
        var env = ProcessInfo.processInfo.environment
        env["OCTOD_CONFIG_DIR"] = tmp.appending(path: "config").path
        env["OCTOD_KEYRING"] = "memory"
        env.merge(extra) { $1 }
        backend = BackendProcess(
            configuration: .init(
                executable: octodPath.map { URL(fileURLWithPath: $0) }, arguments: ["-debug-api"],
                environment: env))
        api = Api(backend: backend)
    }

    func start(files: [String]) async throws {
        let fm = FileManager.default
        try fm.createDirectory(at: root, withIntermediateDirectories: true)
        for f in files {
            let url = root.appending(path: f)
            if f.hasSuffix("/") {
                try fm.createDirectory(at: url, withIntermediateDirectories: true)
            } else {
                try fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
                try Data(repeating: 0x61, count: f.count).write(to: url)
            }
        }
        backend.start()
        try await until { self.backend.state == .ready }
        struct Draft: Encodable {
            struct Settings: Encodable { var root: String }
            var name: String
            var provider: String
            var settings: Settings
        }
        let c: Connection = try await backend.call(
            "connection.create", Draft(name: "paths", provider: "testpaths", settings: .init(root: root.path)))
        connectionId = c.id
    }

    func stop() async {
        await backend.shutdown()
    }

    var top: Location { Location(connectionId: connectionId, bucket: nil) }
}

struct Timeout: Error {}

@MainActor
func until(_ timeout: Duration = .seconds(10), _ condition: () -> Bool) async throws {
    let deadline = ContinuousClock.now + timeout
    while !condition() {
        guard ContinuousClock.now < deadline else { throw Timeout() }
        try await Task.sleep(for: .milliseconds(10))
    }
}

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct ObjectBrowserTests {
    @Test func listsFoldersFirstInBackendOrder() async throws {
        let s = PathsStand()
        try await s.start(files: ["b.txt", "a-dir/", "a.txt", "z-dir/x.txt"])
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.open(s.top)
        try await until { b.complete }
        #expect(b.rows.map(\.name) == ["a-dir", "z-dir", "a.txt", "b.txt"])
        #expect(b.rows.map(\.isFolder) == [true, true, false, false])
        #expect(b.folderCount == 2)
        #expect(b.objectCount == 2)
        #expect(b.rows.first { $0.name == "b.txt" }?.size == 5)
        #expect(!b.canLoadMore)
    }

    @Test func goingUpFocusesTheFolderLeftAndShowsTheCachedListing() async throws {
        let s = PathsStand()
        try await s.start(files: ["docs/readme.md", "docs/guide/intro.md", "top.txt"])
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.open(s.top)
        try await until { b.complete }
        let docs = try #require(b.rows.first { $0.isFolder })
        b.open(s.top.child(docs.id))
        // Until the first page arrives, the rows of the top are stale.
        #expect(b.stale)
        #expect(b.row(docs.id) == nil)
        try await until { b.complete && !b.stale }
        #expect(b.rows.map(\.name) == ["guide", "readme.md"])

        b.open(s.top, focus: docs.id)
        // From the cache at once, refreshed meanwhile.
        #expect(!b.stale)
        #expect(b.rows.map(\.name) == ["docs", "top.txt"])
        #expect(b.focusKey == docs.id)
        try await until { !b.loading }
        #expect(b.rows.map(\.name) == ["docs", "top.txt"])
    }

    @Test func sortsByOtherKeysOnceComplete() async throws {
        let s = PathsStand()
        try await s.start(files: ["dir/", "ccc.txt", "a.txt", "bb.txt"])
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.setSort(.init(key: .size, ascending: false))
        // Nothing listed yet: back to by name.
        #expect(b.sort == .byName)
        b.open(s.top)
        try await until { b.complete }
        b.setSort(.init(key: .size, ascending: false))
        #expect(b.sort.key == .size)
        // Folders stay first.
        #expect(b.rows.map(\.name) == ["dir", "ccc.txt", "bb.txt", "a.txt"])
        b.setSort(.init(key: .name, ascending: false))
        #expect(b.rows.map(\.name) == ["dir", "ccc.txt", "bb.txt", "a.txt"])
        b.setSort(.byName)
        #expect(b.rows.map(\.name) == ["dir", "a.txt", "bb.txt", "ccc.txt"])
    }

    @Test func searchListsMatchesAtAnyDepth() async throws {
        let s = PathsStand()
        try await s.start(files: ["logs/app-1.log", "logs/app-2.log", "logs/db.log"])
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.open(s.top)
        try await until { b.complete }
        b.setSearch("logs/app")
        try await until { b.complete && !b.loading }
        #expect(b.rows.map(\.id) == ["logs/app-1.log", "logs/app-2.log"])
        b.setSearch("")
        try await until { b.complete && !b.loading }
        #expect(b.rows.map(\.name) == ["logs"])
    }

    @Test func missingFolderIsAnError() async throws {
        let s = PathsStand()
        try await s.start(files: ["a.txt"])
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.open(s.top.child("gone/"))
        try await until { b.error != nil }
        #expect(b.rows.isEmpty)
        #expect(b.error?.kind == RPCError.Kind.notFound)
    }

    @Test func headReadsAnObject() async throws {
        let s = PathsStand()
        try await s.start(files: ["note.txt"])
        defer { Task { await s.stop() } }
        let h = try await s.api.objectHead(connectionId: s.connectionId, bucket: nil, key: "note.txt")
        #expect(h.key == "note.txt")
        #expect(h.size == 8)
        #expect(h.lastModified != nil)
    }

    @Test func connectionsLoadWithTheirProfiles() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let c = Connections(api: s.api)
        await c.reload()
        #expect(c.items.map(\.name) == ["paths"])
        let p = try #require(c.profiles[s.connectionId]?.value)
        #expect(p.addressing == .paths)
        #expect(p.offers("browse"))
        #expect(!p.offers("buckets"))
    }

    @Test func locationParent() {
        let top = Location(connectionId: "c", bucket: "b")
        #expect(top.parent == nil)
        #expect(top.child("a/").parent == top)
        #expect(top.child("a/b/").parent == top.child("a/"))
    }
}
