import Foundation
import os

/// A message the backend sent without an id (docs/rpc.md, Server notifications).
public struct RPCNotification: Sendable {
    public let method: String
    /// The whole line; `params(_:)` decodes its `params`.
    public let line: Data

    // periphery:ignore:parameters type - it only fixes T at the call site
    public func params<T: Decodable>(_ type: T.Type = T.self) throws -> T {
        try JSONDecoder.rpc.decode(ParamsEnvelope<T>.self, from: line).params
    }
}

/// JSON-RPC 2.0 over NDJSON: correlates answers with calls by id, turns task
/// cancellation into `$/cancelRequest` and passes notifications on. The
/// transport is outside: `write` sends one line, `feed` takes what was read.
public actor RPCClient {
    public typealias Writer = @Sendable (Data) throws -> Void

    public nonisolated let notifications: AsyncStream<RPCNotification>

    private let write: Writer
    private let notify: AsyncStream<RPCNotification>.Continuation
    private var framer = LineFramer()
    private var nextID = 1
    private var pending: [Int: CheckedContinuation<Data, any Error>] = [:]
    private let log = Logger(subsystem: "org.octobucket.Octobucket", category: "rpc")

    public init(write: @escaping Writer) {
        self.write = write
        (notifications, notify) = AsyncStream.makeStream(bufferingPolicy: .unbounded)
    }

    /// Calls `method` with `params` (a JSON object, nil for none) and returns
    /// the line of the answer; `decodeResult` reads its `result`. The call is
    /// answered even when the task is canceled: by the backend, with kind
    /// `canceled`.
    public func call(_ method: String, params: Data?) async throws -> Data {
        let id = nextID
        nextID += 1
        let request = try Self.request(id: id, method: method, params: params)
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (c: CheckedContinuation<Data, any Error>) in
                // A cancel that ran before this point found no pending call.
                if Task.isCancelled {
                    c.resume(
                        throwing: RPCError(
                            code: RPCError.canceledCode, message: "request canceled",
                            kind: RPCError.Kind.canceled))
                    return
                }
                pending[id] = c
                do {
                    try write(request)
                } catch {
                    pending[id] = nil
                    c.resume(throwing: RPCError.backendUnavailable("write: \(error)"))
                }
            }
        } onCancel: {
            Task { await self.cancel(id) }
        }
    }

    /// Decodes the `result` of an answer line returned by `call`.
    public nonisolated static func decodeResult<R: Decodable>(
        _ type: R.Type, from line: Data
    ) throws -> R {
        try JSONDecoder.rpc.decode(ResultEnvelope<R>.self, from: line).result
    }

    /// Takes a chunk read from the backend's stdout.
    public func feed(_ chunk: Data) {
        let (lines, overflowed) = framer.append(chunk)
        if overflowed {
            log.error("dropped a line longer than \(LineFramer.maxLine) bytes")
        }
        for line in lines {
            handle(line)
        }
    }

    /// Fails every pending call with `error` (the backend is gone).
    public func failAll(_ error: RPCError) {
        // Taken first: a caller woken here may call again at once.
        let calls = pending
        pending = [:]
        for c in calls.values {
            c.resume(throwing: error)
        }
    }

    public var pendingCount: Int { pending.count }

    private func cancel(_ id: Int) {
        guard pending[id] != nil else { return }
        let line = #"{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":\#(id)}}"#
        try? write(Data((line + "\n").utf8))
    }

    private func handle(_ line: Data) {
        let probe: Probe
        do {
            probe = try JSONDecoder.rpc.decode(Probe.self, from: line)
        } catch {
            log.error("unreadable line from the backend: \(error, privacy: .public)")
            return
        }
        switch probe.id {
        case .absent:
            if let method = probe.method {
                notify.yield(RPCNotification(method: method, line: line))
            }
        case .null:
            let what = probe.error.map { "\($0.code) \($0.message)" } ?? "no error"
            log.error("protocol error from the backend: \(what, privacy: .public)")
        case .number(let id):
            // An answer nobody waits for (canceled locally, or of another
            // client generation) is dropped.
            guard let c = pending.removeValue(forKey: id) else { return }
            if let e = probe.error {
                c.resume(throwing: e.rpcError)
            } else {
                c.resume(returning: line)
            }
        case .other:
            break
        }
    }

    private static func request(id: Int, method: String, params: Data?) throws -> Data {
        var line = Data(#"{"jsonrpc":"2.0","id":\#(id),"method":"#.utf8)
        line.append(try JSONEncoder().encode(method))
        if let params {
            line.append(Data(#","params":"#.utf8))
            line.append(params)
        }
        line.append(Data("}\n".utf8))
        return line
    }
}

private struct Probe: Decodable {
    enum ID {
        case absent, null, number(Int), other
    }

    var id: ID
    var method: String?
    var error: WireError?

    enum CodingKeys: String, CodingKey {
        case id, method, error
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        if !c.contains(.id) {
            id = .absent
        } else if try c.decodeNil(forKey: .id) {
            id = .null
        } else if let n = try? c.decode(Int.self, forKey: .id) {
            id = .number(n)
        } else {
            id = .other
        }
        method = try c.decodeIfPresent(String.self, forKey: .method)
        error = try c.decodeIfPresent(WireError.self, forKey: .error)
    }
}

private struct ResultEnvelope<R: Decodable>: Decodable {
    var result: R
}

private struct ParamsEnvelope<P: Decodable>: Decodable {
    var params: P
}

extension JSONDecoder {
    /// Decodes the timestamps of the protocol (RFC 3339, with or without
    /// fractions of a second).
    public static var rpc: JSONDecoder {
        let d = JSONDecoder()
        d.dateDecodingStrategy = .custom { decoder in
            let c = try decoder.singleValueContainer()
            let s = try c.decode(String.self)
            if let date = RFC3339.date(from: s) {
                return date
            }
            throw DecodingError.dataCorruptedError(
                in: c, debugDescription: "not an RFC 3339 time: \(s)")
        }
        return d
    }
}

extension JSONEncoder {
    public static var rpc: JSONEncoder {
        let e = JSONEncoder()
        e.outputFormatting = [.withoutEscapingSlashes]
        e.dateEncodingStrategy = .custom { date, encoder in
            var c = encoder.singleValueContainer()
            try c.encode(date.formatted(.iso8601))
        }
        return e
    }
}

public enum RFC3339 {
    /// Parses Go's RFC 3339 times: up to nine fractional digits, which the
    /// Foundation parsers do not all take, are split off and added back.
    public static func date(from s: String) -> Date? {
        var whole = s
        var fraction = 0.0
        if let t = s.firstIndex(of: "T"), let dot = s[t...].firstIndex(of: ".") {
            let digits = s[s.index(after: dot)...].prefix(while: \.isNumber)
            fraction = Double("0." + digits) ?? 0
            whole = String(s[..<dot]) + s[digits.endIndex...]
        }
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f.date(from: whole).map { $0.addingTimeInterval(fraction) }
    }
}
