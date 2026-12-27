import Foundation
import Testing
@testable import OctoRPC

/// The lines a client wrote.
final class Sent: @unchecked Sendable {
    private let lock = NSLock()
    private var lines: [String] = []
    var failing = false

    func write(_ data: Data) throws {
        lock.lock()
        defer { lock.unlock() }
        if failing {
            throw CocoaError(.fileWriteUnknown)
        }
        lines.append(String(decoding: data, as: UTF8.self))
    }

    var all: [String] {
        lock.lock()
        defer { lock.unlock() }
        return lines
    }

    func json(_ i: Int) -> [String: Any] {
        let data = Data(all[i].utf8)
        return (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
    }

    /// Waits until `n` lines were written.
    func wait(for n: Int) async {
        while all.count < n {
            try? await Task.sleep(for: .milliseconds(1))
        }
    }
}

struct Pong: Decodable, Equatable {
    var pong: Bool
}

private func client() -> (RPCClient, Sent) {
    let sent = Sent()
    return (RPCClient { try sent.write($0) }, sent)
}

@Suite struct RPCClientTests {
    @Test func requestIsOneJSONLine() async throws {
        let (c, sent) = client()
        let call = Task { try await c.call("bucket.list", params: Data(#"{"connectionId":"c1"}"#.utf8)) }
        await sent.wait(for: 1)
        #expect(sent.all[0].hasSuffix("}\n"))
        #expect(!sent.all[0].dropLast().contains("\n"))
        let req = sent.json(0)
        #expect(req["jsonrpc"] as? String == "2.0")
        #expect(req["id"] as? Int == 1)
        #expect(req["method"] as? String == "bucket.list")
        #expect((req["params"] as? [String: String]) == ["connectionId": "c1"])
        await c.feed(Data(#"{"jsonrpc":"2.0","id":1,"result":{"pong":true}}"#.utf8 + [10]))
        let line = try await call.value
        #expect(try RPCClient.decodeResult(Pong.self, from: line) == Pong(pong: true))
    }

    @Test func noParamsLeavesThemOut() async throws {
        let (c, sent) = client()
        let call = Task { try await c.call("ping", params: nil) }
        await sent.wait(for: 1)
        #expect(sent.json(0)["params"] == nil)
        await c.feed(Data("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n".utf8))
        _ = try await call.value
    }

    @Test func answersSplitAndJoinedAcrossChunks() async throws {
        let (c, sent) = client()
        let a = Task { try await c.call("a", params: nil) }
        await sent.wait(for: 1)
        let b = Task { try await c.call("b", params: nil) }
        await sent.wait(for: 2)
        let both =
            "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"pong\":false}}\r\n"
            + "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"pong\":true}}\n"
        let bytes = Data(both.utf8)
        await c.feed(bytes.prefix(10))
        await c.feed(bytes.dropFirst(10).prefix(50))
        await c.feed(bytes.dropFirst(60))
        #expect(try RPCClient.decodeResult(Pong.self, from: try await a.value).pong)
        #expect(try !RPCClient.decodeResult(Pong.self, from: try await b.value).pong)
    }

    @Test func errorCarriesData() async throws {
        let (c, sent) = client()
        let call = Task { try await c.call("object.delete", params: nil) }
        await sent.wait(for: 1)
        let line =
            #"{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"Access Denied","data":{"kind":"accessDenied","detail":"bucketWritesRefused","field":"name","params":{"max":3},"partial":{"deleted":2}}}}"#
        await c.feed(Data((line + "\n").utf8))
        await #expect(
            throws: RPCError(
                code: -32000, message: "Access Denied", kind: "accessDenied",
                detail: "bucketWritesRefused", field: "name", params: .object(["max": .number(3)]),
                partial: .object(["deleted": .number(2)]))
        ) {
            try await call.value
        }
    }

    @Test func errorWithoutDataIsInternal() async throws {
        let (c, sent) = client()
        let call = Task { try await c.call("x", params: nil) }
        await sent.wait(for: 1)
        await c.feed(Data(#"{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"boom"}}"#.utf8 + [10]))
        do {
            _ = try await call.value
            Issue.record("no error")
        } catch let e as RPCError {
            #expect(e.kind == RPCError.Kind.internal)
            #expect(e.code == -32603)
        }
    }

    @Test func garbageAndUnknownIdsAreSkipped() async throws {
        let (c, sent) = client()
        let call = Task { try await c.call("ping", params: nil) }
        await sent.wait(for: 1)
        await c.feed(Data("not json\n{\"jsonrpc\":\"2.0\",\"id\":99,\"result\":{}}\n".utf8))
        await c.feed(Data(#"{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"parse"}}"#.utf8 + [10]))
        #expect(await c.pendingCount == 1)
        await c.feed(Data(#"{"jsonrpc":"2.0","id":1,"result":{"pong":true}}"#.utf8 + [10]))
        _ = try await call.value
    }

    @Test func notificationsArePassedOn() async throws {
        let (c, _) = client()
        var it = c.notifications.makeAsyncIterator()
        await c.feed(Data(#"{"jsonrpc":"2.0","method":"lock.changed","params":{"locked":true}}"#.utf8 + [10]))
        let n = await it.next()
        #expect(n?.method == "lock.changed")
        struct Changed: Decodable { var locked: Bool }
        #expect(try n?.params(Changed.self).locked == true)
    }

    @Test func cancelSendsCancelRequestAndWaitsForTheAnswer() async throws {
        let (c, sent) = client()
        let call = Task { try await c.call("debug.sleep", params: nil) }
        await sent.wait(for: 1)
        call.cancel()
        await sent.wait(for: 2)
        #expect(sent.json(1)["method"] as? String == "$/cancelRequest")
        #expect((sent.json(1)["params"] as? [String: Int]) == ["id": 1])
        #expect(await c.pendingCount == 1)
        let canceled = #"{"jsonrpc":"2.0","id":1,"error":{"code":-32800,"message":"request canceled","data":{"kind":"canceled"}}}"#
        await c.feed(Data((canceled + "\n").utf8))
        do {
            _ = try await call.value
            Issue.record("no error")
        } catch let e as RPCError {
            #expect(e.isCanceled)
        }
    }

    @Test func failAllFailsEveryPendingCall() async throws {
        let (c, sent) = client()
        let a = Task { try await c.call("a", params: nil) }
        let b = Task { try await c.call("b", params: nil) }
        await sent.wait(for: 2)
        await c.failAll(.backendCrashed())
        for t in [a, b] {
            await #expect(throws: RPCError.backendCrashed()) { try await t.value }
        }
        #expect(await c.pendingCount == 0)
    }

    @Test func writeFailureIsBackendUnavailable() async throws {
        let (c, sent) = client()
        sent.failing = true
        do {
            _ = try await c.call("ping", params: nil)
            Issue.record("no error")
        } catch let e as RPCError {
            #expect(e.kind == RPCError.Kind.backendUnavailable)
        }
        #expect(await c.pendingCount == 0)
    }
}

@Suite struct LineFramerTests {
    @Test func dropsOverlongLineAndKeepsTheNext() {
        var f = LineFramer()
        let big = Data(repeating: UInt8(ascii: "x"), count: LineFramer.maxLine + 1)
        let first = f.append(big)
        #expect(first.overflowed)
        #expect(first.lines.isEmpty)
        let next = f.append(Data("tail\nok\n".utf8))
        #expect(next.lines == [Data("ok".utf8)])
    }
}

@Suite struct RFC3339Tests {
    @Test(arguments: [
        ("2026-11-17T03:14:00Z", 1_794_885_240.0),
        ("2026-11-17T03:14:00.5Z", 1_794_885_240.5),
        ("2026-11-17T04:14:00.123456789+01:00", 1_794_885_240.123456789),
    ])
    func parsesGoTimes(give: String, want: Double) throws {
        let d = try #require(RFC3339.date(from: give))
        #expect(abs(d.timeIntervalSince1970 - want) < 0.000_01)
    }
}
