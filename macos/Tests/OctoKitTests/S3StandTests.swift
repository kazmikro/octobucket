import Foundation
import Testing
import OctoRPC
@testable import OctoKit

/// The S3 stand of deploy/rustfs (RustFS, `make rustfs-up`), seeded by its seed.sh:
/// the tests skip when it does not answer.
let s3Endpoint = ProcessInfo.processInfo.environment["OCTO_TEST_S3_ENDPOINT"] ?? "http://127.0.0.1:19000"

let s3StandUp: Bool = {
    guard octodPath != nil else { return false }
    let p = Process()
    p.executableURL = URL(fileURLWithPath: "/usr/bin/curl")
    p.arguments = ["-fsS", "--max-time", "2", s3Endpoint + "/health"]
    p.standardOutput = FileHandle.nullDevice
    p.standardError = FileHandle.nullDevice
    do {
        try p.run()
        p.waitUntilExit()
        return p.terminationStatus == 0
    } catch {
        return false
    }
}()

@MainActor
final class S3Stand {
    let stand = PathsStand()
    private(set) var connectionId = ""

    var api: Api { stand.api }

    func start() async throws {
        try await stand.start(files: [])
        struct Draft: Encodable {
            struct Settings: Encodable {
                var endpoint: String
                var accessKeyId: String
                var pathStyle: Bool
            }
            var name: String
            var provider: String
            var settings: Settings
            var secrets: [String: String]
        }
        let c: Connection = try await stand.backend.call(
            "connection.create",
            Draft(
                name: "rustfs", provider: "rustfs",
                settings: .init(endpoint: s3Endpoint, accessKeyId: "admin", pathStyle: true),
                secrets: ["secretAccessKey": "admin-secret-0001"]))
        connectionId = c.id
    }

    func stop() async {
        await stand.stop()
    }

    func bucket(_ name: String, _ prefix: String = "") -> Location {
        Location(connectionId: connectionId, bucket: name, prefix: prefix)
    }
}

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp, "needs the S3 stand (make rustfs-up)"))
struct S3StandTests {
    @Test func bucketsWithTheirSettingsAndProfiles() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let c = Connections(api: s.api)
        await c.reload()
        let profile = try #require(c.profiles[s.connectionId]?.value)
        #expect(profile.addressing == .buckets)
        await c.loadBuckets(s.connectionId)
        let names = try #require(c.buckets[s.connectionId]?.value).map(\.name)
        #expect(names.contains("seed-plain"))
        #expect(names.contains("seed-versioned"))
        #expect(names.contains("seed-locked"))

        let versioned = Connections.BucketKey(connectionId: s.connectionId, bucket: "seed-versioned")
        let locked = Connections.BucketKey(connectionId: s.connectionId, bucket: "seed-locked")
        await c.loadBucket(versioned)
        await c.loadBucket(locked)
        #expect(c.bucketInfo[versioned]?.value?.versioning == "Enabled")
        #expect(c.bucketInfo[locked]?.value?.objectLock == true)
        let bucketProfile = try #require(c.profile(for: s.bucket("seed-versioned")))
        #expect(bucketProfile.offers("versioning"))
        #expect(bucketProfile.offers("storageClasses"))
    }

    @Test func pagesUntilTheListingIsComplete() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.open(s.bucket("seed-plain", "many/"))
        try await until { !b.loading && !b.rows.isEmpty }
        #expect(b.rows.count == ObjectBrowser.pageSize)
        #expect(!b.complete)
        // Not complete: by name, in the backend's order, whatever was asked for.
        b.setSort(.init(key: .size, ascending: false))
        #expect(b.sort == .byName)
        let firstPage = b.rows.map(\.id)
        #expect(firstPage == firstPage.sorted { Array($0.utf8).lexicographicallyPrecedes(Array($1.utf8)) })
        while b.canLoadMore {
            b.loadMore()
            try await until(.seconds(30)) { !b.loading }
        }
        #expect(b.complete)
        #expect(b.rows.count == 2500)
        #expect(Set(b.rows.map(\.id)).count == 2500)
        b.setSort(.init(key: .name, ascending: false))
        #expect(b.rows.first?.id == "many/obj-2500.txt")
    }

    @Test func headOfAnObject() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let h = try await s.api.objectHead(connectionId: s.connectionId, bucket: "seed-plain", key: "empty.bin")
        #expect(h.size == 0)
        #expect(h.etag?.isEmpty == false)
        #expect(h.encryption?.mode.isEmpty == false)
    }

    @Test func missingBucketIsNotFound() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.open(s.bucket("no-such-bucket-\(UUID().uuidString.prefix(8).lowercased())"))
        try await until { b.error != nil }
        #expect(b.error?.kind == RPCError.Kind.notFound)
    }
}

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp, "needs the S3 stand (make rustfs-up)"))
struct S3OperationsTests {
    @Test func bucketLifeFromCreateToForcedDelete() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let api = s.api
        let c = s.connectionId
        #expect(try await api.bucketCheckName(connectionId: c, name: "Bad_Name").reason != nil)
        let name = "octo-mac-\(UUID().uuidString.prefix(8).lowercased())"
        #expect(try await api.bucketCheckName(connectionId: c, name: name).reason == nil)
        _ = try await api.bucketCreate(connectionId: c, name: name, objectLock: false)
        #expect(try await api.bucketList(connectionId: c).contains { $0.name == name })

        let folder = try await api.objectCreateFolder(connectionId: c, bucket: name, prefix: "", name: "docs")
        #expect(folder == "docs/")
        let local = FileManager.default.temporaryDirectory.appending(path: "octo-s3-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: local, withIntermediateDirectories: true)
        for i in 0..<5 {
            try Data("file \(i)".utf8).write(to: local.appending(path: "f\(i).txt"))
        }
        let t = Transfers(api: api)
        let up = try await t.upload([local.path], to: s.bucket(name, "docs/"), onConflict: .ask)
        #expect(up.queued == 5)
        try await until(.seconds(20)) { t.activeCount == 0 }
        let count = try await api.objectCount(connectionId: c, bucket: name, prefix: "docs/")
        #expect(count.objects >= 5)

        let ops = Operations(api: api)
        let op = ops.start()
        let del = try await api.objectDelete(connectionId: c, bucket: name, keys: [], prefixes: ["docs/"], opId: op)
        #expect(del.failed == 0)
        #expect(del.deleted >= 5)

        _ = try await api.objectCreateFolder(connectionId: c, bucket: name, prefix: "", name: "left")
        let state = try await api.bucketEmptyState(connectionId: c, bucket: name)
        #expect(!state.empty)
        await #expect(throws: RPCError.self) {
            try await api.bucketDelete(connectionId: c, name: name, force: false, opId: nil)
        }
        try await api.bucketDelete(connectionId: c, name: name, force: true, opId: ops.start())
        #expect(try await !api.bucketList(connectionId: c).contains { $0.name == name })
    }
}

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp, "needs the S3 stand (make rustfs-up)"))
struct S3CopyTests {
    @Test func serverCopyBetweenBucketsAndNoMoveFromVersioned() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let c = s.connectionId
        let name = "octo-mac-copy-\(UUID().uuidString.prefix(8).lowercased())"
        _ = try await s.api.bucketCreate(connectionId: c, name: name, objectLock: false)
        let copies = Copies(api: s.api)
        let input = CopyInput(
            source: s.bucket("seed-plain", "nested/"), keys: [], prefixes: ["nested/a/"],
            dest: s.bucket(name, "copied/"), mode: .copy)
        #expect(try await copies.check(input).reason == nil)
        let r = try await copies.start(input, onConflict: .ask)
        let id = try #require(r.copy?.id)
        try await until(.seconds(30)) { copies.items.first { $0.id == id }?.running == false }
        let done = try #require(copies.items.first { $0.id == id })
        #expect(done.failed == 0)
        #expect(done.copied > 0)
        #expect(try await s.api.objectCount(connectionId: c, bucket: name, prefix: "copied/").objects == done.copied)

        let move = CopyInput(
            source: s.bucket("seed-versioned"), keys: ["config/alive.yaml"], prefixes: [],
            dest: s.bucket(name), mode: .move)
        // RustFS removes a source on condition, but not from a versioned bucket.
        #expect(try await copies.check(move).reason == "copyMoveVersioned")
        try await s.api.bucketDelete(connectionId: c, name: name, force: true, opId: nil)
    }
}

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp, "needs the S3 stand (make rustfs-up)"))
struct S3EncryptionTests {
    @Test func visibleRowsAreCheckedOnce() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let b = ObjectBrowser(api: s.api)
        b.encryptionDelay = .zero
        b.open(s.bucket("seed-plain", "nested/a/"))
        try await until { b.complete }
        let objects = b.rows.filter { !$0.isFolder }
        #expect(!objects.isEmpty)
        b.checkEncryption(b.rows.map(\.id))
        try await until(.seconds(20)) { b.encryptionKnown == objects.count }
        #expect(b.encryptionFailed.isEmpty)
        // RustFS without a configured key keeps no server-side encryption.
        #expect(b.rows.filter { !$0.isFolder }.allSatisfy { $0.encryption?.mode == "notDetected" })
        // A listing of the same folder remembers it now.
        b.reload()
        try await until { b.complete && !b.loading }
        #expect(b.encryptionKnown == objects.count)
    }
}

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp, "needs the S3 stand (make rustfs-up)"))
struct S3VersionTests {
    /// A versioned bucket of its own: deleted, restored, promoted, a version deleted.
    @Test func versionsDeletedRestorePromote() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let api = s.api
        let c = s.connectionId
        let name = "octo-mac-ver-\(UUID().uuidString.prefix(8).lowercased())"
        _ = try await api.bucketCreate(connectionId: c, name: name, objectLock: true)
        let local = FileManager.default.temporaryDirectory.appending(path: "octo-ver-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: local, withIntermediateDirectories: true)
        let file = local.appending(path: "app.yaml")
        let t = Transfers(api: api)
        for text in ["one", "two", "three"] {
            try Data(text.utf8).write(to: file)
            _ = try await t.upload([file.path], to: s.bucket(name, "config/"), onConflict: .replace)
            try await until(.seconds(20)) { t.activeCount == 0 }
        }
        _ = try await api.objectDelete(connectionId: c, bucket: name, keys: ["config/app.yaml"], prefixes: [], opId: nil)

        let v = VersionBrowser(api: api)
        v.open(s.bucket(name, "config/"), mode: .versions)
        try await until { !v.loading }
        let g = try #require(v.group("config/app.yaml"))
        #expect(g.deleted)
        #expect(g.versions.count == 4)
        #expect(v.versionCount == 3)
        #expect(v.markerCount == 1)

        v.open(s.bucket(name, "config/"), mode: .deleted)
        try await until { !v.loading }
        #expect(v.deleted.map(\.key) == ["config/app.yaml"])
        #expect(v.deleted.first?.versionCount == 3)

        let r = try await api.objectRestore(connectionId: c, bucket: name, keys: ["config/app.yaml"], opId: nil)
        #expect(r.restored == 1)
        v.open(s.bucket(name, "config/"), mode: .versions)
        try await until { !v.loading }
        let restored = try #require(v.group("config/app.yaml"))
        #expect(!restored.deleted)
        let oldest = try #require(restored.versions.last)
        let newId = try await api.objectPromoteVersion(connectionId: c, bucket: name, key: oldest.key, versionId: oldest.versionId)
        #expect(!newId.isEmpty)
        let head = try await api.objectHead(connectionId: c, bucket: name, key: "config/app.yaml")
        #expect(head.size == 3)

        // A version under a legal hold stays; without it, it goes.
        try await api.objectSetLegalHold(connectionId: c, bucket: name, key: oldest.key, versionId: oldest.versionId, on: true)
        #expect(
            try await api.objectGetRetention(connectionId: c, bucket: name, key: oldest.key, versionId: oldest.versionId).legalHold == true)
        do {
            try await api.objectDeleteVersion(connectionId: c, bucket: name, key: oldest.key, versionId: oldest.versionId)
            Issue.record("deleted under a legal hold")
        } catch let e as RPCError {
            #expect(e.detail == "legalHold")
        }
        try await api.objectSetLegalHold(connectionId: c, bucket: name, key: oldest.key, versionId: oldest.versionId, on: false)
        try await api.objectDeleteVersion(connectionId: c, bucket: name, key: oldest.key, versionId: oldest.versionId)

        let check = try await api.objectCheckRetention(
            connectionId: c, bucket: name, key: "config/app.yaml", versionId: nil, RetentionChange(mode: "GOVERNANCE", days: 1))
        #expect(check.reason == nil)
        #expect(check.retainUntil != nil)
        try await api.bucketDelete(connectionId: c, name: name, force: true, opId: nil)
    }
}

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp, "needs the S3 stand (make rustfs-up)"))
struct S3AdminTests {
    @Test func lifecycleRevisionsAndEmptyingRulesKept() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let api = s.api
        let c = s.connectionId
        let name = "octo-mac-adm-\(UUID().uuidString.prefix(8).lowercased())"
        _ = try await api.bucketCreate(connectionId: c, name: name, objectLock: false)
        try await api.bucketSetVersioning(connectionId: c, bucket: name, status: "Enabled")
        #expect(try await api.bucketInfo(connectionId: c, bucket: name).versioning == "Enabled")

        var rule = LifecycleRule(id: "logs", prefix: "logs/")
        rule.expirationDays = 30
        #expect(try await api.bucketCheckLifecycleRule(connectionId: c, bucket: name, rule: rule, tagsText: nil).reason == nil)
        let bad = try await api.bucketCheckLifecycleRule(connectionId: c, bucket: name, rule: LifecycleRule(id: "x"), tagsText: nil)
        #expect(bad.reason != nil)
        let tagged = try await api.bucketCheckLifecycleRule(connectionId: c, bucket: name, rule: rule, tagsText: "team=ops\nkeep=no")
        #expect(tagged.tags == ["team": "ops", "keep": "no"])

        let empty = try await api.bucketGetLifecycle(connectionId: c, bucket: name)
        #expect(empty.rules.isEmpty)
        let saved = try await api.bucketPutLifecycle(connectionId: c, bucket: name, revision: empty.revision ?? "", rules: [rule])
        // The old revision no longer names the stored rules.
        do {
            _ = try await api.bucketPutLifecycle(connectionId: c, bucket: name, revision: empty.revision ?? "", rules: [])
            Issue.record("saved over a changed configuration")
        } catch let e as RPCError {
            #expect(e.detail == "lifecycleChanged")
        }
        _ = try await api.bucketScheduleEmpty(connectionId: c, bucket: name)
        let withEmptying = try await api.bucketGetLifecycle(connectionId: c, bucket: name)
        #expect(withEmptying.rules.contains { $0.managed == "empty" })
        #expect(withEmptying.revision != saved.revision)
        // Saving everything read keeps the emptying rules.
        var edited = withEmptying.rules
        if let i = edited.firstIndex(where: { $0.id == "logs" }) {
            edited[i].expirationDays = 60
        }
        _ = try await api.bucketPutLifecycle(connectionId: c, bucket: name, revision: withEmptying.revision ?? "", rules: edited)
        let after = try await api.bucketGetLifecycle(connectionId: c, bucket: name)
        #expect(after.rules.contains { $0.managed == "empty" })
        #expect(after.rules.first { $0.id == "logs" }?.expirationDays == 60)
        try await api.bucketCancelEmpty(connectionId: c, bucket: name)

        let plan = try await api.bucketPlanAbortUploads(connectionId: c, bucket: name, uploads: nil, olderThanDays: 1)
        #expect(plan.count == 0)
        #expect(try await api.bucketListUploads(connectionId: c, bucket: name).isEmpty)
        try await api.bucketDelete(connectionId: c, name: name, force: true, opId: nil)
    }

    @Test func policyFromATemplateWithItsRisksConfirmed() async throws {
        let s = S3Stand()
        try await s.start()
        defer { Task { await s.stop() } }
        let api = s.api
        let c = s.connectionId
        let name = "octo-mac-pol-\(UUID().uuidString.prefix(8).lowercased())"
        _ = try await api.bucketCreate(connectionId: c, name: name, objectLock: true)

        let none = try await api.bucketGetPolicy(connectionId: c, bucket: name)
        #expect(none.policy.isEmpty)
        let syntax = try await api.bucketCheckPolicy(connectionId: c, bucket: name, policy: "{\n  \"Statement\": [,]\n}")
        #expect(syntax.reason == "policyJsonSyntax")
        #expect(syntax.params?["line"]?.int == 2)
        let templates = try await api.bucketPolicyTemplates(connectionId: c, bucket: name)
        let publicRead = try #require(templates.first { $0.id == "publicRead" })
        let check = try await api.bucketCheckPolicy(connectionId: c, bucket: name, policy: publicRead.policy)
        #expect(check.reason == nil)
        #expect(!(check.risks ?? []).isEmpty)
        do {
            _ = try await api.bucketPutPolicy(
                connectionId: c, bucket: name, revision: none.revision, policy: publicRead.policy, confirmRisks: nil)
            Issue.record("saved risks unconfirmed")
        } catch let e as RPCError {
            #expect(e.detail == "policyRisksUnconfirmed")
        }
        let rev = try await api.bucketPutPolicy(
            connectionId: c, bucket: name, revision: none.revision,
            policy: publicRead.policy, confirmRisks: check.confirmation)
        #expect(try await !api.bucketGetPolicy(connectionId: c, bucket: name).policy.isEmpty)
        _ = try await api.bucketDeletePolicy(
            connectionId: c, bucket: name,
            revision: rev.isEmpty
                ? try await api.bucketGetPolicy(connectionId: c, bucket: name).revision : rev)

        #expect(try await api.bucketGetObjectLock(connectionId: c, bucket: name).enabled)
        let lock = try await api.bucketCheckObjectLockDefault(connectionId: c, bucket: name, mode: "GOVERNANCE", days: 7, years: nil)
        #expect(lock.reason == nil)
        #expect(lock.retainUntil != nil)
        try await api.bucketSetObjectLockDefault(connectionId: c, bucket: name, mode: "GOVERNANCE", days: 7, years: nil)
        #expect(try await api.bucketGetObjectLock(connectionId: c, bucket: name).days == 7)
        try await api.bucketSetObjectLockDefault(connectionId: c, bucket: name, mode: "", days: nil, years: nil)
        try await api.bucketDelete(connectionId: c, name: name, force: true, opId: nil)
    }
}

/// The S3 stand with TLS (deploy/rustfs, rustfs-tls): Octobucket sends SSE-C keys over HTTPS only.
let s3TLSEndpoint = "https://127.0.0.1:19443"
let s3TLSCert: String? = {
    let url = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .appending(path: "../../../deploy/rustfs/certs/public.crt").standardizedFileURL
    return try? String(contentsOf: url, encoding: .utf8)
}()

@MainActor
@Suite(.serialized, .enabled(if: s3StandUp && s3TLSCert != nil, "needs the S3 stand with TLS (make rustfs-up)"))
struct S3CustomerKeyTests {
    @Test func customerKeyFromUploadToScan() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let api = s.api
        struct Draft: Encodable {
            struct Settings: Encodable {
                var endpoint: String
                var accessKeyId: String
                var pathStyle: Bool
                var caCert: String
            }
            var name: String
            var provider: String
            var settings: Settings
            var secrets: [String: String]
        }
        let conn: Connection = try await s.backend.call(
            "connection.create",
            Draft(
                // The TLS server has only the stand's root user (deploy/rustfs, throwaway values).
                name: "rustfs-tls", provider: "rustfs",
                settings: .init(endpoint: s3TLSEndpoint, accessKeyId: "octoroot", pathStyle: true, caCert: s3TLSCert ?? ""),
                secrets: ["secretAccessKey": "octoroot-secret-0001"]))
        let c = conn.id
        let name = "octo-mac-ssec-\(UUID().uuidString.prefix(8).lowercased())"
        _ = try await api.bucketCreate(connectionId: c, name: name, objectLock: false)
        let profile = try await api.connectionProfile(connectionId: c, bucket: name)
        #expect(profile.offers("sseC"))

        let material = Data((0..<32).map { UInt8(($0 * 7) & 0xFF) }).base64EncodedString()
        let key = try await api.keyImport(name: "ssec-\(name)", key: material)
        try await api.keySetDefault(connectionId: c, bucket: name, keyId: key.id)

        let local = FileManager.default.temporaryDirectory.appending(path: "octo-ssec-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: local, withIntermediateDirectories: true)
        try Data("secret report".utf8).write(to: local.appending(path: "report.txt"))
        let t = Transfers(api: api)
        _ = try await t.upload([local.appending(path: "report.txt").path], to: Location(connectionId: c, bucket: name), onConflict: .ask)
        try await until(.seconds(20)) { t.activeCount == 0 }
        #expect(t.rows.first?.transfer.state == "done")

        let b = ObjectBrowser(api: api)
        b.encryptionDelay = .zero
        b.open(Location(connectionId: c, bucket: name))
        try await until { b.complete }
        b.checkEncryption(b.rows.map(\.id))
        try await until(.seconds(20)) { b.encryptionKnown == 1 }
        #expect(b.rows.first?.encryption?.mode == "sseC")
        #expect(b.rows.first?.encryption?.keyId == key.id)
        #expect(try await api.objectHead(connectionId: c, bucket: name, key: "report.txt").encryption?.keyId == key.id)

        // The object remembers its key; another key does not open it.
        let other = try await api.keyImport(name: "other-\(name)", key: Data((0..<32).map { UInt8(255 - $0) }).base64EncodedString())
        do {
            _ = try await api.objectHead(connectionId: c, bucket: name, key: "report.txt", keyId: other.id)
            Issue.record("read with another key")
        } catch let e as RPCError {
            #expect(e.kind == RPCError.Kind.keyMismatch)
        }
        try await api.keyDelete(id: other.id, confirmObjects: nil, confirmPlaces: nil)
        try await api.keySetDefault(connectionId: c, bucket: name, keyId: nil)
        let verified = try await api.encryptionVerify(
            connectionId: c, bucket: name, key: "report.txt", versionId: nil, keyId: key.id, remember: true)
        #expect(verified.mode == "sseC")

        let scans = Scans(api: api)
        try await scans.start(Location(connectionId: c, bucket: name), sample: nil)
        try await until(.seconds(30)) { scans.scan(for: Location(connectionId: c, bucket: name))?.running == false }
        let scan = try #require(scans.scan(for: Location(connectionId: c, bucket: name)))
        #expect(scan.state == "done")
        #expect(scan.counts?["sseC"] == 1)
        let summary = try await api.encryptionSummary(connectionId: c, bucket: name, prefix: "")
        #expect(summary.known == 1)
        let found = try await api.encryptionFind(connectionId: c, bucket: name, prefix: "", mode: "sseC", after: nil, limit: 10)
        #expect(found.items.map(\.key) == ["report.txt"])

        try await api.bucketDelete(connectionId: c, name: name, force: true, opId: nil)
        try await api.keyClearDefault(connectionId: c, bucket: name)
        let k = try #require(try await api.keyList().first { $0.id == key.id })
        try await api.keyDelete(id: key.id, confirmObjects: k.knownObjects ?? 0, confirmPlaces: k.places?.count ?? 0)
    }
}
