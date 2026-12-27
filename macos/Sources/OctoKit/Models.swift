import Foundation
import OctoRPC

// The types of the methods this client calls, as docs/rpc.md describes them.
// Fields a client must not rely on being there are optional.

public struct Empty: Codable, Sendable {
    public init() {}
}

public struct Items<T: Decodable & Sendable>: Decodable, Sendable {
    public var items: [T]
}

/// `{key, text}`: a code the client translates, and the English original.
public struct TextRef: Decodable, Hashable, Sendable {
    public var key: String
    public var text: String
}

public struct Connection: Decodable, Identifiable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var provider: String
    public var kind: String
    public var summary: String?
}

public struct ConnectionList: Decodable, Sendable {
    public var items: [Connection]
    public var legacyIgnored: Bool?
}

public struct Bucket: Decodable, Hashable, Sendable {
    public var name: String
    public var created: Date?
}

/// A code with the values its text shows (`writesRefused`, a feature's `reason`).
public struct Reason: Decodable, Hashable, Sendable {
    public var reason: String
    public var params: JSONValue?
}

public struct BucketInfo: Decodable, Hashable, Sendable {
    public var name: String
    /// `Enabled`, `Suspended` or empty (never enabled, or listed in `unreadable`).
    public var versioning: String
    public var objectLock: Bool
    public var emptySince: Date?
    public var emptyExpected: Date?
    public var writesRefused: Reason?
    public var unreadable: [String]?
}

public struct Descriptor: Decodable, Hashable, Sendable {
    public var id: String
    public var kind: String
    public var name: TextRef
    public var hint: TextRef?
    public var badge: String?
}

public struct Feature: Decodable, Hashable, Sendable {
    public enum Status: String, Decodable, Sendable {
        case supported, partial, disabled, unsupported, unknown
    }

    public var id: String
    public var status: Status
    public var reason: String?
    public var params: JSONValue?
}

public struct Profile: Decodable, Hashable, Sendable {
    /// How the connection names places (docs/rpc.md, Profiles).
    public enum Addressing: String, Decodable, Sendable {
        case buckets, paths, none
    }

    public var kind: String
    public var provider: Descriptor
    public var addressing: Addressing
    public var features: [Feature]

    public func feature(_ id: String) -> Feature? {
        features.first { $0.id == id }
    }

    /// Whether a feature may be offered: only `unsupported` hides it, and a
    /// feature the profile does not list (a newer backend) is not offered.
    public func offers(_ id: String) -> Bool {
        guard let f = feature(id) else { return false }
        return f.status != .unsupported
    }
}

public struct Encryption: Decodable, Hashable, Sendable {
    /// `sseC`, `sseS3`, `sseKms`, `notDetected` or `unknown`.
    public var mode: String
    public var kmsKeyId: String?
    public var keyId: String?

    public init(mode: String, kmsKeyId: String? = nil, keyId: String? = nil) {
        self.mode = mode
        self.kmsKeyId = kmsKeyId
        self.keyId = keyId
    }
}

public struct ObjectEntry: Decodable, Hashable, Sendable {
    public var key: String
    public var size: Int64
    /// As the backend wrote it: what it remembers an object by goes back
    /// exactly (`encryption.check`), with every fractional digit.
    public var lastModifiedText: String?
    public var etag: String?
    public var storageClass: String?
    public var encryption: Encryption?

    public var lastModified: Date? { lastModifiedText.flatMap(RFC3339.date) }

    enum CodingKeys: String, CodingKey {
        case key, size, etag, storageClass, encryption
        case lastModifiedText = "lastModified"
    }
}

public struct ObjectPage: Decodable, Sendable {
    public var prefixes: [String]?
    public var objects: [ObjectEntry]?
    public var nextToken: String?
    public var complete: Bool
    /// The lines of a key list this page found nothing for.
    public var missing: [String]?
}

public struct ObjectHead: Decodable, Hashable, Sendable {
    public var key: String
    public var size: Int64
    public var lastModified: Date?
    public var etag: String?
    public var storageClass: String?
    public var contentType: String?
    public var versionId: String?
    public var metadata: [String: String]?
    public var lockMode: String?
    public var retainUntil: Date?
    public var legalHold: Bool?
    public var encryption: Encryption?
}

public struct Activity: Decodable, Sendable {
    public struct Job: Decodable, Sendable {
        public var name: String
        public var queued: Bool?
    }

    public var active: Bool
    public var uploads: Int
    public var downloads: Int
    public var queued: Int
    public var copies: Int
    public var moves: Int
    public var scans: Int
    public var deletions: Int
    public var restores: Int
    public var jobs: [Job]?
}

// MARK: Providers and connections (docs/rpc.md, Providers and connections)

public struct FormField: Decodable, Hashable, Sendable, Identifiable {
    public enum Kind: String, Decodable, Sendable {
        case text, number, password, bool, path, url, pem, choice, pin, signIn
        case unknown

        public init(from decoder: any Decoder) throws {
            self = Kind(rawValue: try decoder.singleValueContainer().decode(String.self)) ?? .unknown
        }
    }

    public struct Choice: Decodable, Hashable, Sendable {
        public var id: String
        public var label: TextRef
    }

    public struct Derived: Decodable, Hashable, Sendable {
        public var hint: TextRef
        public var edit: TextRef
    }

    public var id: String
    public var type: Kind
    public var label: TextRef
    public var placeholder: String?
    public var placeholderText: TextRef?
    public var required: Bool?
    public var secret: Bool?
    public var choices: [Choice]?
    public var editable: Bool?
    public var `default`: JSONValue?
    public var section: String?
    public var half: Bool?
    public var monospace: Bool?
    public var derived: Derived?
    public var clear: TextRef?
    public var fromFile: TextRef?
    public var warning: TextRef?
    public var action: TextRef?

    public var isSecret: Bool { secret ?? false }
}

public struct FormSection: Decodable, Hashable, Sendable, Identifiable {
    public var id: String
    public var title: TextRef
    public var collapsed: Bool?
}

/// A provider with the form of its connections.
public struct ProviderDescriptor: Decodable, Hashable, Sendable, Identifiable {
    public var id: String
    public var kind: String
    public var name: TextRef
    public var hint: TextRef
    public var badge: String?
    public var keysUrl: String?
    public var form: [FormField]
    public var sections: [FormSection]?
}

/// What a draft or a saved connection should change before it is used.
public struct ConnectionWarning: Decodable, Hashable, Sendable {
    public var code: String
    public var field: String?
    public var needsAck: Bool?
}

public struct FieldProblem: Decodable, Hashable, Sendable {
    public var field: String
    public var reason: String
    public var params: JSONValue?
}

public struct Resolved: Decodable, Sendable {
    public var settings: JSONValue
    public var fieldErrors: [FieldProblem]
    public var derived: [String]?
    public var testable: Bool
    public var warnings: [ConnectionWarning]?
}

public struct TestResult: Decodable, Sendable {
    public var bucketCount: Int?
    public var latencyMs: Int
    public var summary: String?
    public var warnings: [String]?
    public var profile: Profile
}

/// A saved connection as `connection.get` returns it: settings, the names of
/// the stored secrets and those the keyring lost.
public struct ConnectionDetail: Decodable, Sendable {
    public var id: String
    public var name: String
    public var provider: String
    public var kind: String
    public var settings: JSONValue
    public var secrets: [String]?
    public var secretsMissing: [String]?
}

public struct KeyedObjects: Decodable, Sendable {
    public struct Key: Decodable, Sendable {
        public var id: String
        public var name: String
        public var objects: Int
    }

    public var objects: Int
    public var keys: [Key]?
}

public struct Draft: Encodable, Sendable {
    public var name: String
    public var provider: String
    public var settings: JSONValue
    public var secrets: [String: String]?
    public var files: [String: String]?
    public var signIn: String?
    public var acknowledged: [String]?

    public init(
        name: String, provider: String, settings: JSONValue, secrets: [String: String]? = nil,
        files: [String: String]? = nil, signIn: String? = nil, acknowledged: [String]? = nil
    ) {
        self.name = name
        self.provider = provider
        self.settings = settings
        self.secrets = secrets
        self.files = files
        self.signIn = signIn
        self.acknowledged = acknowledged
    }
}

public struct SignInStart: Decodable, Sendable {
    public var signInId: String
    public var url: String
    public var modes: [String]?
    public var expiresAt: Date?
}

public struct SignInResult: Decodable, Sendable {
    public var account: String?
    public var accountChanged: Bool?
}

// MARK: Transfers (docs/rpc.md, Transfers)

public struct Transfer: Decodable, Identifiable, Hashable, Sendable {
    public enum Kind: String, Decodable, Sendable {
        case upload, download
    }

    public var id: String
    public var kind: Kind
    public var connectionId: String
    public var bucket: String?
    public var key: String
    public var localPath: String
    /// `queued`, `running`, `done`, `failed` or `canceled`: only named;
    /// counting goes by `active` and `ended`.
    public var state: String
    public var bytes: Int64
    public var total: Int64
    public var error: RPCError?
    public var started: Date?
    public var finished: Date?
    public var waitingUntil: Date?
    public var active: Bool
    public var ended: Bool

    public static func == (a: Transfer, b: Transfer) -> Bool {
        a.id == b.id && a.state == b.state && a.bytes == b.bytes && a.total == b.total
            && a.waitingUntil == b.waitingUntil && a.error == b.error && a.localPath == b.localPath
    }

    public func hash(into h: inout Hasher) {
        h.combine(id)
    }
}

public struct SkippedPath: Decodable, Hashable, Sendable {
    public var localPath: String?
    public var key: String?
    public var reason: String
}

public struct PathError: Decodable, Sendable {
    public var localPath: String
    public var error: RPCError
}

/// The answer of `transfer.upload` with `localPaths`.
public struct UploadResult: Decodable, Sendable {
    public var items: [Transfer]
    public var conflicts: [String]?
    public var conflictsTruncated: Bool?
    public var conflictPaths: [String]?
    public var errors: [PathError]?
    public var requiresReplace: Bool?
    public var skipped: [SkippedPath]?
    public var skippedTruncated: Bool?
    public var skippedCounts: [String: Int]?
}

public struct DownloadFolderResult: Decodable, Sendable {
    public var localPath: String
    public var items: [Transfer]
    public var skipped: [SkippedPath]?
    public var skippedTruncated: Bool?
    public var skippedCounts: [String: Int]?
}

// MARK: Objects and buckets: checks, counts, deletion

/// The answer of a check (`bucket.checkName`, `object.checkFolderName`, …):
/// the first problem, none for valid input.
public struct CheckResult: Decodable, Sendable {
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
}

public struct ObjectCount: Decodable, Sendable {
    public var objects: Int
    public var bytes: Int64
    /// Why `object.delete` would not delete the folder.
    public var deleteReason: String?
}

public struct ExportListResult: Decodable, Sendable {
    public var objects: Int
    public var bytes: Int64
}

public struct DeleteResult: Decodable, Sendable {
    public struct ItemError: Decodable, Sendable {
        public var key: String
        public var code: String?
        public var message: String
        public var detail: String?
    }

    public var deleted: Int
    public var failed: Int
    public var errors: [ItemError]?
    public var errorsTruncated: Bool?
}

public struct EmptyState: Decodable, Sendable {
    public var scheduled: Bool
    /// `YYYY-MM-DD`
    public var since: String?
    public var expected: String?
    public var empty: Bool
}

public struct ScheduledEmpty: Decodable, Sendable {
    public var warnings: [String]?
    public var expected: String?
}

public struct OperationProgress: Decodable, Sendable {
    public var opId: String
    public var done: Int
    /// -1: not known.
    public var total: Int
}

// MARK: Copying and moving (docs/rpc.md, Copying and moving objects)

public struct CopyInput: Encodable, Sendable, Hashable {
    public enum Mode: String, Codable, Sendable {
        case copy, move
    }

    public var connectionId: String
    public var bucket: String?
    /// The folder the selection is in.
    public var prefix: String
    public var keys: [String]?
    public var prefixes: [String]?
    public var destConnectionId: String?
    public var destBucket: String
    public var destPrefix: String
    /// The user typed the destination rather than picked it.
    public var destTyped: Bool?
    public var mode: Mode

    public init(
        source: Location, keys: [String], prefixes: [String], dest: Location, typed: Bool = false, mode: Mode
    ) {
        connectionId = source.connectionId
        bucket = source.bucket
        prefix = source.prefix
        self.keys = keys.isEmpty ? nil : keys
        self.prefixes = prefixes.isEmpty ? nil : prefixes
        destConnectionId = dest.connectionId == source.connectionId ? nil : dest.connectionId
        destBucket = dest.bucket ?? ""
        destPrefix = dest.prefix
        destTyped = typed ? true : nil
        self.mode = mode
    }
}

public struct Copy: Decodable, Identifiable, Sendable {
    public struct ItemError: Decodable, Sendable {
        public var key: String
        public var kind: String?
        public var detail: String?
        public var message: String
    }

    public var id: String
    public var connectionId: String
    public var bucket: String?
    public var prefix: String?
    public var destConnectionId: String?
    public var destBucket: String?
    public var destPrefix: String?
    public var mode: CopyInput.Mode
    /// `running`, `done`, `failed` or `canceled`.
    public var state: String
    public var total: Int
    public var copied: Int
    public var bytes: Int64
    public var skipped: Int
    public var deleted: Int
    public var kept: Int
    public var failed: Int
    public var errors: [ItemError]?
    public var errorsTruncated: Bool?
    public var message: String?
    public var started: Date?
    public var finished: Date?
    public var waitingUntil: Date?

    public var running: Bool { state == "running" }

    /// Where it writes.
    public var destination: Location {
        Location(
            connectionId: destConnectionId ?? connectionId,
            bucket: (destBucket ?? "").isEmpty ? nil : destBucket, prefix: destPrefix ?? "")
    }
}

public struct CopyStart: Decodable, Sendable {
    public var copy: Copy?
    public var conflicts: [String]?
    public var conflictsTruncated: Bool?
    public var requiresReplace: Bool?
}

// MARK: Encryption keys (docs/rpc.md, Encryption keys)

public struct KeyPlace: Decodable, Hashable, Sendable {
    public var connectionId: String
    public var bucket: String?
    public var objects: Int
    public var removed: Bool?
    public var connectionName: String?
    public var `where`: String?
}

public struct KeyUse: Decodable, Hashable, Sendable {
    public var connectionId: String
    public var bucket: String?
}

/// A saved customer key (SSE-C): never its material, only its name and fingerprint.
public struct SSECKey: Decodable, Identifiable, Hashable, Sendable {
    public var id: String
    public var name: String
    /// 16 hex digits of the SHA-256 of the key.
    public var fingerprint: String
    public var created: Date?
    public var uses: [KeyUse]?
    public var knownObjects: Int?
    public var places: [KeyPlace]?
}

public struct KeyCheck: Decodable, Sendable {
    public var format: String
    public var bits: Int
    public var fingerprint: String?
    public var problems: [FieldProblem]?
}

public struct KeyDefault: Decodable, Hashable, Sendable {
    public var connectionId: String
    public var bucket: String?
    public var keyId: String?
}

// MARK: Encryption of objects

public struct EncryptionCheck: Decodable, Sendable {
    public struct Item: Decodable, Sendable {
        public var key: String
        public var versionId: String?
        public var encryption: Encryption?
        public var error: RPCError?
        public var cached: Bool?
    }

    public var items: [Item]
    public var requests: Int?
}

// MARK: Versions (docs/rpc.md, Versioning)

public struct ObjectVersion: Decodable, Hashable, Sendable, Identifiable {
    public var key: String
    public var versionId: String
    public var isLatest: Bool
    public var isDeleteMarker: Bool
    public var size: Int64?
    public var lastModifiedText: String?
    public var etag: String?
    public var storageClass: String?
    public var encryption: Encryption?

    public var id: String { key + "\u{0}" + versionId }
    public var lastModified: Date? { lastModifiedText.flatMap(RFC3339.date) }

    enum CodingKeys: String, CodingKey {
        case key, versionId, isLatest, isDeleteMarker, size, etag, storageClass, encryption
        case lastModifiedText = "lastModified"
    }
}

public struct VersionPage: Decodable, Sendable {
    public var prefixes: [String]?
    public var versions: [ObjectVersion]?
    public var nextToken: String?
}

public struct DeletedObject: Decodable, Hashable, Sendable, Identifiable {
    public var key: String
    public var deletedAt: Date?
    public var markers: Int?
    public var versionCount: Int?
    public var lastVersionId: String?
    public var lastSize: Int64?
    public var lastModified: Date?
    public var lastStorageClass: String?
    /// Why `object.restore` would skip it (`noVersions`).
    public var restoreBlocked: String?

    public var id: String { key }
}

public struct DeletedPage: Decodable, Sendable {
    public var items: [DeletedObject]?
    public var nextToken: String?
    public var scanned: Int?
}

public struct RestoreResult: Decodable, Sendable {
    public struct Skipped: Decodable, Sendable {
        public var key: String
        public var reason: String
    }

    public struct ItemError: Decodable, Sendable {
        public var key: String
        public var kind: String?
        public var message: String
    }

    public var restored: Int
    public var skipped: [Skipped]?
    public var errors: [ItemError]?
}

public struct Retention: Decodable, Sendable {
    /// `GOVERNANCE`, `COMPLIANCE`, or empty for none.
    public var mode: String?
    public var retainUntil: Date?
    public var legalHold: Bool?
}

/// A retention change the user asks for: a mode and exactly one period.
public struct RetentionChange: Encodable, Sendable, Hashable {
    public var mode: String
    public var days: Int?
    public var hours: Int?
    public var years: Int?
    public var retainUntil: String?
    public var bypassGovernance: Bool?

    public init(
        mode: String, days: Int? = nil, hours: Int? = nil, years: Int? = nil,
        retainUntil: String? = nil, bypassGovernance: Bool = false
    ) {
        self.mode = mode
        self.days = days
        self.hours = hours
        self.years = years
        self.retainUntil = retainUntil
        self.bypassGovernance = bypassGovernance ? true : nil
    }
}

public struct RetentionCheck: Decodable, Sendable {
    public var retainUntil: Date?
    public var modes: [String]?
    public var requiresBypass: Bool?
    public var requiresConfirmation: Bool?
    /// What the user confirms; sent back unchanged with `object.putRetention`.
    public var confirmation: JSONValue?
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
}

// MARK: Sync jobs (docs/rpc.md, Sync jobs)

public struct JobEndpoint: Codable, Hashable, Sendable {
    public enum Kind: String, Codable, Sendable {
        case local, connection
    }

    public var type: Kind
    public var path: String?
    public var connectionId: String?
    public var bucket: String?
    public var prefix: String?
    /// The person typed `prefix` (input only).
    public var prefixTyped: Bool?
    public var keyId: String?

    public static func local(_ path: String) -> JobEndpoint {
        JobEndpoint(type: .local, path: path)
    }

    public static func connection(_ id: String, bucket: String?, prefix: String, typed: Bool = false, keyId: String? = nil) -> JobEndpoint {
        JobEndpoint(type: .connection, connectionId: id, bucket: bucket, prefix: prefix, prefixTyped: typed ? true : nil, keyId: keyId)
    }
}

public struct JobOptions: Codable, Hashable, Sendable {
    public var transfers: Int
    public var bwLimitMBps: Double
    public var retries: Int
    public var checksum: Bool
    public var maxDelete: Int

    public init(transfers: Int = 4, bwLimitMBps: Double = 0, retries: Int = 3, checksum: Bool = false, maxDelete: Int = 0) {
        self.transfers = transfers
        self.bwLimitMBps = bwLimitMBps
        self.retries = retries
        self.checksum = checksum
        self.maxDelete = maxDelete
    }
}

public struct JobFilters: Codable, Hashable, Sendable {
    public var include: [String]?
    public var exclude: [String]?
    public var minSizeBytes: Int64?
    public var maxSizeBytes: Int64?
    public var minAgeSeconds: Int64?
    public var maxAgeSeconds: Int64?
    public var deleteExcluded: Bool?

    public init() {}

    public var isEmpty: Bool {
        (include ?? []).isEmpty && (exclude ?? []).isEmpty && (minSizeBytes ?? 0) == 0 && (maxSizeBytes ?? 0) == 0
            && (minAgeSeconds ?? 0) == 0 && (maxAgeSeconds ?? 0) == 0 && deleteExcluded != true
    }
}

public struct JobInput: Codable, Hashable, Sendable {
    public enum Mode: String, Codable, Sendable, CaseIterable {
        case sync, copy, move
    }

    public var name: String
    public var mode: Mode
    public var source: JobEndpoint
    public var dest: JobEndpoint
    public var options: JobOptions
    public var filters: JobFilters?

    public init(name: String, mode: Mode, source: JobEndpoint, dest: JobEndpoint, options: JobOptions, filters: JobFilters? = nil) {
        self.name = name
        self.mode = mode
        self.source = source
        self.dest = dest
        self.options = options
        self.filters = filters
    }
}

public struct SkipReport: Decodable, Hashable, Sendable {
    public struct Path: Decodable, Hashable, Sendable {
        public var path: String
        public var reason: String
    }

    public var paths: [Path]?
    public var counts: [String: Int]?
    public var truncated: Bool?
}

public struct RunStats: Decodable, Hashable, Sendable {
    public var bytes: Int64?
    public var totalBytes: Int64?
    public var transfers: Int64?
    public var totalTransfers: Int64?
    public var checks: Int64?
    public var totalChecks: Int64?
    public var deletes: Int64?
    public var errors: Int64?
    public var speed: Double?
    public var eta: Double?
    public var elapsedTime: Double?
}

public struct JobRun: Decodable, Hashable, Sendable {
    public struct FileError: Decodable, Hashable, Sendable {
        public var path: String?
        public var message: String
    }

    /// `idle`, `queued`, `running`, `done`, `failed`, `canceled`, `interrupted`.
    public var state: String
    public var started: Date?
    public var finished: Date?
    public var stats: RunStats?
    public var errors: [FileError]?
    public var skipped: SkipReport?
    public var message: String?
    /// A code to show instead of `message`.
    public var detail: String?

    public var active: Bool { state == "queued" || state == "running" }
}

public struct PlanSummary: Decodable, Hashable, Sendable {
    public struct Item: Decodable, Hashable, Sendable {
        /// `add`, `update`, `delete`, `deleteSource`, `deleteDir`.
        public var op: String
        public var path: String
        public var size: Int64?
    }

    public struct KeyCheck: Decodable, Hashable, Sendable {
        public var side: String
        public var keyId: String?
        public var checked: Int
        public var needKey: Int
        public var otherKey: Int
        public var examples: [String]?
    }

    public var at: Date?
    public var add: Int
    public var update: Int
    public var delete: Int
    public var same: Int
    public var deleteSource: Int?
    public var deleteDirs: Int?
    public var bytes: Int64?
    public var items: [Item]?
    public var truncated: Bool?
    public var errors: [JobRun.FileError]?
    public var skipped: SkipReport?
    public var deletesRecoverable: Bool?
    public var sourceEmpty: Bool?
    public var overThreshold: Bool?
    /// Why `job.run` needs `confirmDeletes` equal to `delete`.
    public var confirmReason: String?
    public var expiresAt: Date?
    public var keyChecks: [KeyCheck]?
}

public struct Job: Decodable, Identifiable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var mode: JobInput.Mode
    public var source: JobEndpoint
    public var dest: JobEndpoint
    public var options: JobOptions
    public var filters: JobFilters?
    public var run: JobRun?
    public var plan: PlanSummary?
    /// `job.run` would start it now; else `runBlocked` says why.
    public var canRun: Bool?
    public var runBlocked: String?

    public var input: JobInput {
        JobInput(name: name, mode: mode, source: source, dest: dest, options: options, filters: filters)
    }
}

public struct JobDefaults: Decodable, Sendable {
    public struct Limit: Decodable, Sendable {
        public var min: Double
        public var max: Double
    }

    public struct Limits: Decodable, Sendable {
        public var transfers: Limit
        public var retries: Limit
        public var bwLimitMBps: Limit
        public var maxDelete: Limit
    }

    public var mode: JobInput.Mode
    public var options: JobOptions
    public var limits: Limits
}

/// `job.validate`: the first problem, and a warning that does not stop saving.
public struct JobCheck: Decodable, Sendable {
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
    public var warning: FieldProblem?
}

public struct LocalStat: Decodable, Sendable {
    public var exists: Bool
    public var isDir: Bool
    public var files: Int64
    public var bytes: Int64
    public var truncated: Bool
    public var filtered: Bool?
}

// MARK: Bucket administration (docs/rpc.md, Bucket administration)

public struct LifecycleRule: Codable, Hashable, Sendable, Identifiable {
    public var id: String
    public var enabled: Bool
    public var prefix: String
    public var tags: [String: String]?
    public var expirationDays: Int?
    public var expiredDeleteMarker: Bool?
    public var noncurrentDays: Int?
    public var noncurrentNewerVersions: Int?
    public var abortIncompleteDays: Int?
    /// Stored settings the editor does not show (output only; kept by the backend).
    public var extra: [String]?
    /// `empty`: a rule of `bucket.scheduleEmpty` (output only).
    public var managed: String?

    public init(id: String = "", enabled: Bool = true, prefix: String = "") {
        self.id = id
        self.enabled = enabled
        self.prefix = prefix
    }
}

public struct Lifecycle: Decodable, Sendable {
    public var rules: [LifecycleRule]
    public var emptySince: String?
    public var emptyExpected: String?
    /// Names the stored rules as read: `bucket.putLifecycle` saves over them only.
    public var revision: String?
}

public struct LifecycleSaved: Decodable, Sendable {
    public var warnings: [String]?
    public var revision: String?
}

public struct RuleCheck: Decodable, Sendable {
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
    public var tags: [String: String]?
}

public struct ObjectLockConfig: Decodable, Sendable {
    public var enabled: Bool
    public var mode: String?
    public var days: Int?
    public var years: Int?
}

public struct ObjectLockDefaultCheck: Decodable, Sendable {
    public var retainUntil: Date?
    public var days: Int?
    public var years: Int?
    public var requiresConfirmation: Bool?
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
}

public struct BucketPolicy: Decodable, Sendable {
    /// "" for none.
    public var policy: String
    public var revision: String

    public init(policy: String, revision: String) {
        self.policy = policy
        self.revision = revision
    }
}

public struct PolicyRisk: Decodable, Hashable, Sendable {
    public var code: String
    public var statement: String
    public var principal: String
    public var actions: [String]?
    public var resources: [String]?

    /// The risk as the params of its code's text (as the Qt client passes it).
    public var params: JSONValue {
        var o: [String: JSONValue] = [
            "statement": .string(statement), "principal": .string(principal),
            "actions": .array((actions ?? []).map { .string($0) }),
        ]
        if let resources {
            o["resources"] = .array(resources.map { .string($0) })
        }
        return .object(o)
    }
}

public struct PolicyCheck: Decodable, Sendable {
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
    public var risks: [PolicyRisk]?
    /// Sent back as `confirmRisks` with `bucket.putPolicy` of this very text.
    public var confirmation: JSONValue?
    /// The user types the bucket's name to confirm (a lockout).
    public var confirmByName: Bool?
}

/// The keyGrants params of a profile: the fields that name a key and the
/// access levels.
public struct KeyGrantParams: Decodable, Hashable, Sendable {
    public var fields: [FormField]
    public var levels: [String]

    public init?(_ params: JSONValue?) {
        guard let params, let data = try? JSONEncoder().encode(params),
            let p = try? JSONDecoder().decode(KeyGrantParams.self, from: data)
        else { return nil }
        self = p
    }
}

/// A statement of a policy that gives one key access to the whole bucket.
public struct KeyGrant: Decodable, Hashable, Sendable, Identifiable {
    public var principal: String
    public var values: [String: String]
    public var level: String

    public var id: String { principal }
}

public struct KeyGrantCheck: Decodable, Sendable {
    public var field: String?
    public var reason: String?
    public var params: JSONValue?
}

public struct PolicyTemplate: Decodable, Hashable, Sendable, Identifiable {
    public var id: String
    public var policy: String
}

public struct MultipartUpload: Decodable, Hashable, Sendable, Identifiable {
    public var key: String
    public var uploadId: String
    public var initiated: Date?
    public var parts: Int?
    public var size: Int64?

    public var id: String { uploadId }
}

public struct UploadRef: Codable, Hashable, Sendable {
    public var key: String
    public var uploadId: String

    public init(key: String, uploadId: String) {
        self.key = key
        self.uploadId = uploadId
    }
}

public struct AbortPlan: Decodable, Sendable {
    public var count: Int
    public var oldest: Date?
    public var newest: Date?
    public var parts: Int?
    public var size: Int64?
    public var uncounted: Int?
    /// Names the set: `bucket.abortUploads` aborts only that set.
    public var plan: String
}

public struct AbortResult: Decodable, Sendable {
    public var aborted: Int
    public var alreadyGone: Int?
    public var errors: [JSONValue]?
}

// MARK: Encryption overview (docs/rpc.md, Encryption overview)

public struct EncryptionScan: Decodable, Identifiable, Sendable {
    public var id: String
    public var connectionId: String
    public var bucket: String
    public var prefix: String
    /// `full` or `sample`.
    public var kind: String
    /// `running`, `done`, `failed`, `canceled`.
    public var state: String
    public var listed: Int
    public var selected: Int
    public var checked: Int
    public var cached: Int
    public var failed: Int
    public var requests: Int
    public var counts: [String: Int]?
    public var message: String?

    public var running: Bool { state == "running" }
}

public struct EncryptionSummary: Decodable, Sendable {
    public var counts: [String: Int]
    public var known: Int
}

public struct EncryptionFound: Decodable, Sendable {
    public struct Item: Decodable, Hashable, Sendable {
        public var key: String
        public var encryption: Encryption
    }

    public var items: [Item]
    /// The `after` of the next page; empty at the end.
    public var next: String?
}
