import Foundation
import Testing
import OctoRPC
@testable import OctoKit

@MainActor
private func localFiles(_ files: [String: String]) throws -> URL {
    let dir = FileManager.default.temporaryDirectory.appending(path: "octo-local-\(UUID().uuidString)")
    for (path, content) in files {
        let url = dir.appending(path: path)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data(content.utf8).write(to: url)
    }
    return dir
}

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct TransfersTests {
    @Test func uploadsAskThenSkipThenReplace() async throws {
        let s = PathsStand()
        try await s.start(files: ["up/a.txt"])
        defer { Task { await s.stop() } }
        let local = try localFiles(["a.txt": "new a", "b.txt": "b"])
        let t = Transfers(api: s.api)
        let dest = s.top.child("up/")
        let paths = [local.appending(path: "a.txt").path, local.appending(path: "b.txt").path]

        let asked = try await t.upload(paths, to: dest, onConflict: .ask)
        #expect(asked.conflictPaths == [paths[0]])
        #expect(asked.conflicts == ["up/a.txt"])
        #expect(asked.queued == 1)
        #expect(asked.needsDecision)
        try await until { t.activeCount == 0 && !t.rows.isEmpty }
        #expect(try String(contentsOf: s.root.appending(path: "up/b.txt"), encoding: .utf8) == "b")
        #expect(t.finishedUploads[dest] == 1)

        let skipped = try await t.upload([paths[0]], to: dest, onConflict: .skip)
        #expect(skipped.queued == 0)
        #expect(try String(contentsOf: s.root.appending(path: "up/a.txt"), encoding: .utf8) == "up/a.txt".map { _ in "a" }.joined())

        let replaced = try await t.upload([paths[0]], to: dest, onConflict: .replace)
        #expect(replaced.queued == 1)
        try await until { t.activeCount == 0 }
        #expect(try String(contentsOf: s.root.appending(path: "up/a.txt"), encoding: .utf8) == "new a")
        #expect(t.rows.allSatisfy { $0.transfer.state == "done" })
    }

    @Test func uploadOfAnEmptyFolderIsRefusedWithItsReason() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let empty = FileManager.default.temporaryDirectory.appending(path: "octo-empty-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: empty, withIntermediateDirectories: true)
        let t = Transfers(api: s.api)
        let r = try await t.upload([empty.path], to: s.top, onConflict: .ask)
        #expect(r.queued == 0)
        #expect(r.errors.first?.error.detail == "nothingToUpload")
    }

    @Test func downloadsFilesAndFolders() async throws {
        let s = PathsStand()
        try await s.start(files: ["docs/readme.md", "docs/sub/x.txt", "top.txt"])
        defer { Task { await s.stop() } }
        let t = Transfers(api: s.api)
        let out = FileManager.default.temporaryDirectory.appending(path: "octo-dl-\(UUID().uuidString)")
        try FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)

        #expect(await t.download(keys: ["top.txt", "top.txt"], from: s.top, to: out).isEmpty)
        let folders = await t.downloadFolders(["docs/"], from: s.top, to: out)
        #expect(folders.errors.isEmpty)
        try await until { t.activeCount == 0 && t.rows.count == 4 }
        let fm = FileManager.default
        #expect(fm.fileExists(atPath: out.appending(path: "top.txt").path))
        // The second download of the same key gets the next free name.
        #expect(fm.fileExists(atPath: out.appending(path: "top (1).txt").path))
        #expect(fm.fileExists(atPath: out.appending(path: "docs/sub/x.txt").path))
        await t.clearFinished()
        #expect(t.rows.isEmpty)
    }

    @Test func cancelAndInterruptedByARestart() async throws {
        // Slow transfers: 4 KiB/s.
        let s = PathsStand(env: ["OCTOD_DEBUG_TRANSFER_BPS": "4096", "OCTOD_DEBUG_PROGRESS_MS": "50"])
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let local = try localFiles([
            "big1.bin": String(repeating: "x", count: 200_000),
            "big2.bin": String(repeating: "y", count: 200_000),
        ])
        let t = Transfers(api: s.api)
        _ = try await t.upload(
            [local.appending(path: "big1.bin").path, local.appending(path: "big2.bin").path],
            to: s.top, onConflict: .ask)
        try await until { t.rows.contains { $0.transfer.bytes > 0 } }
        #expect(t.progress != nil)

        let first = try #require(t.rows.first)
        await t.cancel(first)
        try await until { t.rows.first?.transfer.state == "canceled" }

        let pid = try #require(s.backend.pid)
        kill(pid, SIGKILL)
        try await until { s.backend.readyCount == 2 }
        await t.resync()
        let other = try #require(t.rows.first { $0.transfer.id != first.transfer.id })
        #expect(other.lost)
        #expect(other.interrupted)
        #expect(t.activeCount == 0)
        // The canceled one had ended before: lost, not interrupted.
        #expect(t.rows.first { $0.transfer.id == first.transfer.id }?.interrupted == false)
    }
}

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct PathOperationsTests {
    @Test func foldersAndDeletion() async throws {
        let s = PathsStand()
        try await s.start(files: ["keep.txt", "full/a.txt"])
        defer { Task { await s.stop() } }
        let api = s.api
        let c = s.connectionId
        #expect(try await api.objectCheckFolderName(connectionId: c, bucket: nil, prefix: "", name: "..").reason != nil)
        #expect(try await api.objectCreateFolder(connectionId: c, bucket: nil, prefix: "", name: "new") == "new/")
        #expect(FileManager.default.fileExists(atPath: s.root.appending(path: "new").path))
        let count = try await api.objectCount(connectionId: c, bucket: nil, prefix: "full/")
        #expect(count.objects == 1)
        let r = try await api.objectDelete(connectionId: c, bucket: nil, keys: ["keep.txt"], prefixes: ["new/"], opId: nil)
        #expect(r.deleted >= 1)
        #expect(r.failed == 0)
        #expect(!FileManager.default.fileExists(atPath: s.root.appending(path: "keep.txt").path))
    }
}

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct CopiesTests {
    @Test func copyAskSkipAndMove() async throws {
        let s = PathsStand()
        try await s.start(files: ["src/a.txt", "src/b.txt", "dst/a.txt"])
        defer { Task { await s.stop() } }
        let copies = Copies(api: s.api)
        let src = s.top.child("src/")
        let dst = s.top.child("dst/")
        let input = CopyInput(source: src, keys: ["src/a.txt", "src/b.txt"], prefixes: [], dest: dst, mode: .copy)
        #expect(try await copies.check(input).reason == nil)

        let asked = try await copies.start(input, onConflict: .ask)
        #expect(asked.copy == nil)
        #expect(asked.conflicts == ["dst/a.txt"])
        let skipped = try await copies.start(input, onConflict: .skip)
        let id = try #require(skipped.copy?.id)
        try await until { copies.items.first { $0.id == id }?.running == false }
        #expect(copies.items.first { $0.id == id }?.copied == 1)
        #expect(copies.finished[dst] == 1)
        #expect(FileManager.default.fileExists(atPath: s.root.appending(path: "dst/b.txt").path))

        var move = input
        move.mode = .move
        move.keys = ["src/a.txt"]
        move.destPrefix = "moved/"
        let moved = try await copies.start(move, onConflict: .ask)
        let mid = try #require(moved.copy?.id)
        try await until { copies.items.first { $0.id == mid }?.running == false }
        #expect(copies.items.first { $0.id == mid }?.deleted == 1)
        #expect(!FileManager.default.fileExists(atPath: s.root.appending(path: "src/a.txt").path))
        #expect(FileManager.default.fileExists(atPath: s.root.appending(path: "moved/a.txt").path))
    }

    @Test func typedDestinationIsJudged() async throws {
        let s = PathsStand()
        try await s.start(files: ["a.txt"])
        defer { Task { await s.stop() } }
        let copies = Copies(api: s.api)
        let input = CopyInput(
            source: s.top, keys: ["a.txt"], prefixes: [],
            dest: s.top.child("x//y/"), typed: true, mode: .copy)
        let r = try await copies.check(input)
        #expect(r.reason == "copyDestEmptyElement")
    }
}
