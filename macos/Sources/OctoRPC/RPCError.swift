import Foundation

/// An error of a call: the backend's `error` object (docs/rpc.md, Errors), or
/// one the client makes itself (`backendUnavailable`, `backendCrashed`).
/// Clients show `detail` (then `kind`) through their texts; `message` is for logs.
public struct RPCError: Error, Sendable, Equatable {
    public var code: Int
    public var message: String
    public var kind: String
    public var detail: String?
    public var field: String?
    public var params: JSONValue?
    public var partial: JSONValue?

    public init(
        code: Int = 0, message: String, kind: String, detail: String? = nil,
        field: String? = nil, params: JSONValue? = nil, partial: JSONValue? = nil
    ) {
        self.code = code
        self.message = message
        self.kind = kind
        self.detail = detail
        self.field = field
        self.params = params
        self.partial = partial
    }

    public static let canceledCode = -32800

    public var isCanceled: Bool { kind == Kind.canceled }
}

extension RPCError {
    /// The `data.kind` values (docs/rpc.md, Errors).
    public enum Kind {
        public static let canceled = "canceled"
        public static let `internal` = "internal"
        // periphery:ignore - the kind of docs/rpc.md; the app does not tell it apart
        public static let `protocol` = "protocol"
        public static let accessDenied = "accessDenied"
        public static let notFound = "notFound"
        public static let appLocked = "appLocked"
        public static let keyRequired = "keyRequired"
        public static let keyMismatch = "keyMismatch"
        /// Client-side: the backend is not running.
        public static let backendUnavailable = "backendUnavailable"
        /// Client-side: the backend exited while the call was pending.
        public static let backendCrashed = "backendCrashed"
    }

    public static func backendUnavailable(_ message: String = "backend unavailable") -> RPCError {
        RPCError(message: message, kind: Kind.backendUnavailable)
    }

    public static func backendCrashed(_ message: String = "backend exited") -> RPCError {
        RPCError(message: message, kind: Kind.backendCrashed)
    }
}

/// The wire form of an error object.
struct WireError: Decodable {
    struct ErrorData: Decodable {
        var kind: String?
        var detail: String?
        var field: String?
        var params: JSONValue?
        var partial: JSONValue?
    }

    var code: Int
    var message: String
    var data: ErrorData?

    var rpcError: RPCError {
        // A JSON-RPC error without data (parse errors and the like) still has
        // a kind a client can show.
        RPCError(
            code: code, message: message, kind: data?.kind ?? RPCError.Kind.internal,
            detail: data?.detail, field: data?.field, params: data?.params,
            partial: data?.partial)
    }
}

/// An error object inside a result (a transfer's or a path's error), in the
/// form of a call's error.
extension RPCError: Decodable {
    public init(from decoder: any Decoder) throws {
        self = try WireError(from: decoder).rpcError
    }
}
