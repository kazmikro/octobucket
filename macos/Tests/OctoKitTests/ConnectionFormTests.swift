import Foundation
import Testing
import OctoRPC
@testable import OctoKit

@MainActor
private func settled(_ f: ConnectionForm) async throws {
    try await until { !f.resolving }
}

@MainActor
private func field(_ f: ConnectionForm, _ id: String) throws -> FormField {
    try #require(f.fields.first { $0.id == id })
}

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct ConnectionFormTests {
    @Test func newConnectionFromTheSchema() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let f = ConnectionForm(api: s.api)
        f.resolveDelay = .zero
        await f.load()
        #expect(f.loaded)
        #expect(!f.providers.isEmpty)
        f.selectProvider("testpaths")
        try await settled(f)
        let root = try field(f, "root")
        #expect(root.type == .path)
        // Required and empty: a problem, shown only once the user changed it.
        #expect(f.fieldErrors.contains { $0.field == "root" })
        #expect(f.problem(root) == nil)
        #expect(!f.canSave)
        // Typed in and erased.
        f.setValue("root", .string("x"))
        f.setValue("root", .string(""))
        try await settled(f)
        #expect(f.problem(root)?.reason == "rootRequired")

        f.setValue("root", .string(s.root.path))
        f.name = "from the form"
        try await settled(f)
        #expect(f.fieldErrors.isEmpty)
        #expect(f.testable)
        await f.runTest()
        guard case .passed(let r) = f.test else {
            Issue.record("test: \(f.test)")
            return
        }
        #expect(r.profile.addressing == .paths)
        let c = try #require(await f.save())
        #expect(c.name == "from the form")
        let list = try await s.api.connectionList()
        #expect(list.items.map(\.name).contains("from the form"))
    }

    @Test func editingKeepsStoredSecrets() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let id = try await s.api.connectionCreate(
            Draft(
                name: "with token", provider: "testdir",
                settings: .object(["root": .string(s.root.path)]), secrets: ["token": "t0ken"])
        ).id
        let f = ConnectionForm(api: s.api, connectionId: id)
        f.resolveDelay = .zero
        await f.load()
        try await settled(f)
        #expect(f.name == "with token")
        #expect(f.string("root") == s.root.path)
        #expect(f.isStored("token"))
        // A secret never comes back; not typed in, it is not sent.
        #expect(f.value("token") == nil)
        #expect(f.draft()?.secrets == nil)
        f.name = "renamed"
        try await settled(f)
        _ = try #require(await f.save())
        let c = try await s.api.connectionGet(id: id)
        #expect(c.name == "renamed")
        #expect(c.secrets == ["token"])
    }

    @Test func switchingProvidersOfTheSameKindKeepsValues() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let f = ConnectionForm(api: s.api)
        f.resolveDelay = .zero
        await f.load()
        f.selectProvider("testdir")
        f.setValue("root", .string(s.root.path))
        f.selectProvider("testpaths")
        #expect(f.string("root") == s.root.path)
        #expect(f.touched.isEmpty)
    }

    @Test func trustOnFirstUse() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let f = ConnectionForm(api: s.api)
        f.resolveDelay = .zero
        await f.load()
        f.selectProvider("testtrust")
        f.setValue("root", .string(s.root.path))
        f.name = "trusted"
        try await settled(f)
        await f.runTest()
        guard case .failed(let e) = f.test else {
            Issue.record("test: \(f.test)")
            return
        }
        #expect(e.kind == "untrusted")
        #expect(e.detail == "identityUnknown")
        let fingerprint = try #require(e.params?["pin"]?["fingerprint"]?.string)
        await f.trust(e)
        guard case .passed = f.test else {
            Issue.record("test after trusting: \(f.test)")
            return
        }
        #expect(f.shown(try field(f, "hostKey"))?["fingerprint"]?.string == fingerprint)
        _ = try #require(await f.save())
    }

    @Test func signingInThroughTheBrowser() async throws {
        let s = PathsStand()
        try await s.start(files: [])
        defer { Task { await s.stop() } }
        let f = ConnectionForm(api: s.api)
        f.resolveDelay = .zero
        await f.load()
        f.selectProvider("testsignin")
        f.setValue("root", .string(s.root.path))
        f.name = "signed in"
        try await settled(f)
        #expect(f.fieldErrors.contains { $0.field == "account" })
        // The fake service signs in at once; following its redirect is the browser.
        await f.startSignIn { url in
            Task.detached { _ = try? await URLSession.shared.data(from: url) }
        }
        try await until { f.signInId != nil || f.signInError != nil }
        #expect(f.signInError == nil)
        try await settled(f)
        #expect(f.fieldErrors.isEmpty)
        #expect(f.shown(try field(f, "account"))?.string?.isEmpty == false)
        _ = try #require(await f.save())
    }

    @Test func dottedPaths() {
        var v = JSONValue.object([:])
        v.set(path: "params.accountId", .string("a1"))
        v.set(path: "region", .string("r"))
        #expect(v.value(at: "params.accountId") == .string("a1"))
        #expect(v["region"] == .string("r"))
    }
}
