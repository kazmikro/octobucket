import Foundation
import Testing
import OctoRPC
@testable import OctoKit

/// 32 bytes as base64.
private let keyA = Data((0..<32).map { UInt8($0) }).base64EncodedString()
private let keyB = Data((0..<32).map { UInt8(255 - $0) }).base64EncodedString()

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct KeysTests {
    @Test func checkImportRenameDefaultsDelete() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let api = s.api

        let short = try await api.keyCheck(name: "k", key: Data(count: 16).base64EncodedString())
        #expect(short.problems?.first?.reason == "keyMaterialLength")
        let good = try await api.keyCheck(name: "Backups", key: keyA)
        #expect(good.problems?.isEmpty ?? true)
        #expect(good.bits == 256)
        let fingerprint = try #require(good.fingerprint)

        let k = try await api.keyImport(name: "Backups", key: keyA)
        #expect(k.fingerprint == fingerprint)
        let dup = try await api.keyCheck(name: "Other", key: keyA)
        #expect(dup.problems?.contains { $0.reason == "keyDuplicate" } == true)
        let taken = try await api.keyCheck(name: "Backups", key: keyB)
        #expect(taken.problems?.contains { $0.reason == "keyNameTaken" } == true)

        _ = try await api.keyRename(id: k.id, name: "Backups 2026")
        try await api.keySetDefault(connectionId: s.connectionId, bucket: nil, keyId: k.id)
        let keys = Keys(api: api)
        await keys.reload()
        let listed = try #require(keys.key(k.id))
        #expect(listed.name == "Backups 2026")
        #expect(listed.uses?.first?.connectionId == s.connectionId)
        #expect(try await api.keyDefaults(connectionId: s.connectionId).first?.keyId == k.id)

        // A default cannot go: new uploads would be left without a key.
        await #expect(throws: RPCError.self) {
            try await api.keyDelete(id: k.id, confirmObjects: nil, confirmPlaces: nil)
        }
        try await api.keySetDefault(connectionId: s.connectionId, bucket: nil, keyId: nil)
        try await api.keyDelete(id: k.id, confirmObjects: nil, confirmPlaces: nil)
        await keys.reload()
        #expect(keys.items.isEmpty)
    }

    @Test func keyFiles() throws {
        let dir = FileManager.default.temporaryDirectory.appending(path: "octo-keys-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let text = dir.appending(path: "key.txt")
        try Data([0xEF, 0xBB, 0xBF] + Array(" \(keyA)\n".utf8)).write(to: text)
        #expect(Keys.readKeyFile(text) == keyA)
        let raw = dir.appending(path: "key.bin")
        let bytes = Data((0..<32).map { UInt8($0) })
        try bytes.write(to: raw)
        #expect(Keys.readKeyFile(raw) == bytes.base64EncodedString())
        let big = dir.appending(path: "big.bin")
        try Data(count: 5000).write(to: big)
        #expect(Keys.readKeyFile(big) == nil)
    }
}
