import Foundation
import OctoRPC

/// The one place the client names backend methods, one function per method
/// (like frontend/qml/Api.qml); the backend's tests check that each
/// `backend.call("…")` here is a method it registers. Only BackendProcess names
/// the lifecycle methods besides.
@MainActor
public struct Api {
    public let backend: BackendProcess

    public init(backend: BackendProcess) {
        self.backend = backend
    }

    public func appActivity() async throws -> Activity {
        try await backend.call("app.activity")
    }

    public func connectionList() async throws -> ConnectionList {
        try await backend.call("connection.list")
    }

    public func connectionProfile(connectionId: String, bucket: String? = nil) async throws -> Profile {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
        }
        return try await backend.call("connection.profile", P(connectionId: connectionId, bucket: bucket))
    }

    public func bucketList(connectionId: String) async throws -> [Bucket] {
        struct P: Encodable {
            var connectionId: String
        }
        let r: Items<Bucket> = try await backend.call("bucket.list", P(connectionId: connectionId))
        return r.items
    }

    public func bucketInfo(connectionId: String, bucket: String) async throws -> BucketInfo {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
        }
        return try await backend.call("bucket.info", P(connectionId: connectionId, bucket: bucket))
    }

    public struct ObjectListParams: Encodable, Sendable {
        public var connectionId: String
        /// None for a connection addressed by paths.
        public var bucket: String?
        public var prefix: String
        public var search: String?
        /// A key list from the root (docs/rpc.md `list`): prefix and search do not apply.
        public var list: String?
        public var pageToken: String?
        public var pageSize: Int?
    }

    public func objectList(_ p: ObjectListParams) async throws -> ObjectPage {
        try await backend.call("object.list", p)
    }

    public func objectHead(
        connectionId: String, bucket: String?, key: String, versionId: String? = nil, keyId: String? = nil
    ) async throws -> ObjectHead {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var key: String
            var versionId: String?
            var keyId: String?
        }
        return try await backend.call(
            "object.head", P(connectionId: connectionId, bucket: bucket, key: key, versionId: versionId, keyId: keyId))
    }

    // MARK: Providers and connections

    public func providerList() async throws -> [ProviderDescriptor] {
        let r: Items<ProviderDescriptor> = try await backend.call("provider.list")
        return r.items
    }

    public func providerProfile(provider: String) async throws -> Profile {
        struct P: Encodable {
            var provider: String
        }
        return try await backend.call("provider.profile", P(provider: provider))
    }

    public func providerResolve(_ draft: Draft, connectionId: String? = nil) async throws -> Resolved {
        struct P: Encodable {
            var draft: Draft
            var id: String?
        }
        return try await backend.call("provider.resolve", P(draft: draft, id: connectionId))
    }

    public func connectionGet(id: String) async throws -> ConnectionDetail {
        try await backend.call("connection.get", IDParams(id: id))
    }

    public func connectionCreate(_ draft: Draft) async throws -> Connection {
        try await backend.call("connection.create", draft)
    }

    public func connectionUpdate(id: String, _ draft: Draft) async throws -> Connection {
        // {id, ...Draft}: the draft's fields beside the id.
        struct P: Encodable {
            var id: String
            var draft: Draft

            func encode(to encoder: any Encoder) throws {
                try draft.encode(to: encoder)
                enum K: String, CodingKey { case id }
                var c = encoder.container(keyedBy: K.self)
                try c.encode(id, forKey: .id)
            }
        }
        return try await backend.call("connection.update", P(id: id, draft: draft))
    }

    public func connectionDelete(id: String) async throws {
        let _: Empty = try await backend.call("connection.delete", IDParams(id: id))
    }

    public func connectionKeyedObjects(id: String) async throws -> KeyedObjects {
        try await backend.call("connection.keyedObjects", IDParams(id: id))
    }

    /// Tests a saved connection (`id`), a draft, or a draft of an edited one
    /// (secrets it does not send are the stored ones).
    public func connectionTest(id: String? = nil, draft: Draft? = nil) async throws -> TestResult {
        struct P: Encodable {
            var id: String?
            var draft: Draft?
        }
        return try await backend.call("connection.test", P(id: id, draft: draft))
    }

    // MARK: Signing in

    public func signinStart(_ draft: Draft, connectionId: String? = nil) async throws -> SignInStart {
        struct P: Encodable {
            var draft: Draft
            var id: String?
        }
        return try await backend.call("signin.start", P(draft: draft, id: connectionId))
    }

    public func signinWait(signInId: String) async throws -> SignInResult {
        try await backend.call("signin.wait", SignInParams(signInId: signInId))
    }

    public func signinComplete(signInId: String, code: String) async throws -> SignInResult {
        struct P: Encodable {
            var signInId: String
            var code: String
        }
        return try await backend.call("signin.complete", P(signInId: signInId, code: code))
    }

    public func signinCancel(signInId: String) async throws {
        let _: Empty = try await backend.call("signin.cancel", SignInParams(signInId: signInId))
    }

    // MARK: Transfers

    public enum OnConflict: String, Encodable, Sendable {
        case ask, skip, replace
    }

    public func transferUpload(
        connectionId: String, bucket: String?, prefix: String, localPaths: [String],
        onConflict: OnConflict, keyId: String? = nil
    ) async throws -> UploadResult {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var prefix: String
            var localPaths: [String]
            var onConflict: OnConflict
            var keyId: String?
        }
        return try await backend.call(
            "transfer.upload",
            P(
                connectionId: connectionId, bucket: bucket, prefix: prefix, localPaths: localPaths,
                onConflict: onConflict, keyId: keyId))
    }

    public func transferDownload(
        connectionId: String, bucket: String?, key: String, versionId: String? = nil,
        folder: String, keyId: String? = nil
    ) async throws -> Transfer {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var key: String
            var versionId: String?
            var folder: String
            var keyId: String?
        }
        return try await backend.call(
            "transfer.download",
            P(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId,
                folder: folder, keyId: keyId))
    }

    public func transferDownloadFolder(
        connectionId: String, bucket: String?, prefix: String, folder: String
    ) async throws -> DownloadFolderResult {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var prefix: String
            var folder: String
        }
        return try await backend.call(
            "transfer.downloadFolder",
            P(
                connectionId: connectionId, bucket: bucket, prefix: prefix, folder: folder))
    }

    public func transferCancel(id: String) async throws {
        let _: Empty = try await backend.call("transfer.cancel", IDParams(id: id))
    }

    public func transferList() async throws -> [Transfer] {
        let r: Items<Transfer> = try await backend.call("transfer.list")
        return r.items
    }

    public func transferClearFinished() async throws -> [Transfer] {
        let r: Items<Transfer> = try await backend.call("transfer.clearFinished")
        return r.items
    }

    // MARK: Folders, buckets, deletion

    /// The rules of a key list (`object.list` `list`); no request is made.
    public func objectCheckList(_ list: String) async throws -> CheckResult {
        struct P: Encodable {
            var list: String
        }
        return try await backend.call("object.checkList", P(list: list))
    }

    public func objectCheckFolderName(connectionId: String, bucket: String?, prefix: String, name: String) async throws -> CheckResult {
        try await backend.call(
            "object.checkFolderName", FolderParams(connectionId: connectionId, bucket: bucket, prefix: prefix, name: name))
    }

    /// The key of the new folder.
    public func objectCreateFolder(connectionId: String, bucket: String?, prefix: String, name: String) async throws -> String {
        struct R: Decodable {
            var key: String
        }
        let r: R = try await backend.call(
            "object.createFolder", FolderParams(connectionId: connectionId, bucket: bucket, prefix: prefix, name: name))
        return r.key
    }

    public func objectCount(connectionId: String, bucket: String?, prefix: String) async throws -> ObjectCount {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var prefix: String
        }
        return try await backend.call("object.count", P(connectionId: connectionId, bucket: bucket, prefix: prefix))
    }

    /// Deletes keys and folders (with what is in them); progress comes as
    /// `operation.progress` of `opId`. An error that stops it carries what
    /// was done as `partial`.
    public func objectDelete(
        connectionId: String, bucket: String?, keys: [String], prefixes: [String], opId: String?
    ) async throws -> DeleteResult {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var keys: [String]?
            var prefixes: [String]?
            var opId: String?
        }
        return try await backend.call(
            "object.delete",
            P(
                connectionId: connectionId, bucket: bucket, keys: keys.isEmpty ? nil : keys,
                prefixes: prefixes.isEmpty ? nil : prefixes, opId: opId))
    }

    /// Writes the list of every object under `prefix` to the CSV file `path`;
    /// progress comes as `operation.progress` of `opId`.
    public func objectExportList(
        connectionId: String, bucket: String?, prefix: String, path: String, opId: String?
    ) async throws -> ExportListResult {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var prefix: String
            var path: String
            var opId: String?
        }
        return try await backend.call(
            "object.exportList",
            P(connectionId: connectionId, bucket: bucket, prefix: prefix, path: path, opId: opId))
    }

    public func bucketCheckName(connectionId: String, name: String) async throws -> CheckResult {
        try await backend.call("bucket.checkName", BucketNameParams(connectionId: connectionId, name: name))
    }

    public func bucketCreate(connectionId: String, name: String, objectLock: Bool) async throws -> Bucket {
        struct P: Encodable {
            var connectionId: String
            var name: String
            var objectLock: Bool
        }
        return try await backend.call("bucket.create", P(connectionId: connectionId, name: name, objectLock: objectLock))
    }

    public func bucketDelete(connectionId: String, name: String, force: Bool, opId: String?) async throws {
        struct P: Encodable {
            var connectionId: String
            var name: String
            var force: Bool
            var opId: String?
        }
        let _: Empty = try await backend.call(
            "bucket.delete", P(connectionId: connectionId, name: name, force: force, opId: opId))
    }

    public func bucketEmptyState(connectionId: String, bucket: String) async throws -> EmptyState {
        try await backend.call("bucket.emptyState", BucketParams(connectionId: connectionId, bucket: bucket))
    }

    public func bucketScheduleEmpty(connectionId: String, bucket: String) async throws -> ScheduledEmpty {
        try await backend.call("bucket.scheduleEmpty", BucketParams(connectionId: connectionId, bucket: bucket))
    }

    public func bucketCancelEmpty(connectionId: String, bucket: String) async throws {
        let _: Empty = try await backend.call("bucket.cancelEmpty", BucketParams(connectionId: connectionId, bucket: bucket))
    }

    // MARK: Copying and moving

    public func copyCheck(_ input: CopyInput) async throws -> CheckResult {
        try await backend.call("copy.check", input)
    }

    public func copyStart(_ input: CopyInput, onConflict: OnConflict) async throws -> CopyStart {
        struct P: Encodable {
            var input: CopyInput
            var onConflict: OnConflict

            func encode(to encoder: any Encoder) throws {
                try input.encode(to: encoder)
                enum K: String, CodingKey { case onConflict }
                var c = encoder.container(keyedBy: K.self)
                try c.encode(onConflict, forKey: .onConflict)
            }
        }
        return try await backend.call("copy.start", P(input: input, onConflict: onConflict))
    }

    public func copyCancel(id: String) async throws {
        let _: Empty = try await backend.call("copy.cancel", IDParams(id: id))
    }

    public func copyList() async throws -> [Copy] {
        let r: Items<Copy> = try await backend.call("copy.list")
        return r.items
    }

    // MARK: Encryption keys

    public func keyList() async throws -> [SSECKey] {
        let r: Items<SSECKey> = try await backend.call("key.list")
        return r.items
    }

    /// Judges a key text (and a name) as `key.import` would; nothing is kept.
    public func keyCheck(name: String?, key: String) async throws -> KeyCheck {
        struct P: Encodable {
            var name: String?
            var key: String
        }
        return try await backend.call("key.check", P(name: name, key: key))
    }

    public func keyImport(name: String, key: String) async throws -> SSECKey {
        struct P: Encodable {
            var name: String
            var key: String
        }
        return try await backend.call("key.import", P(name: name, key: key))
    }

    public func keyRename(id: String, name: String) async throws -> SSECKey {
        struct P: Encodable {
            var id: String
            var name: String
        }
        return try await backend.call("key.rename", P(id: id, name: name))
    }

    /// Deletes a key; one that encrypted known objects only with their
    /// numbers confirmed (`knownObjects`, `places`).
    public func keyDelete(id: String, confirmObjects: Int?, confirmPlaces: Int?) async throws {
        struct P: Encodable {
            var id: String
            var confirmObjects: Int?
            var confirmPlaces: Int?
        }
        let _: Empty = try await backend.call("key.delete", P(id: id, confirmObjects: confirmObjects, confirmPlaces: confirmPlaces))
    }

    public func keyDefaults(connectionId: String) async throws -> [KeyDefault] {
        struct P: Encodable {
            var connectionId: String
        }
        let r: Items<KeyDefault> = try await backend.call("key.defaults", P(connectionId: connectionId))
        return r.items
    }

    /// The default key of a bucket, or of the connection without one; nil
    /// key: no key.
    public func keySetDefault(connectionId: String, bucket: String?, keyId: String?) async throws {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
            var keyId: String?
        }
        let _: Empty = try await backend.call("key.setDefault", P(connectionId: connectionId, bucket: bucket, keyId: keyId))
    }

    /// The bucket follows its connection's default again.
    public func keyClearDefault(connectionId: String, bucket: String?) async throws {
        struct P: Encodable {
            var connectionId: String
            var bucket: String?
        }
        let _: Empty = try await backend.call("key.clearDefault", P(connectionId: connectionId, bucket: bucket))
    }

    // MARK: Encryption of objects

    public struct CheckedObject: Encodable, Sendable {
        public var key: String
        public var versionId: String?
        public var etag: String?
        /// As the listing wrote it.
        public var lastModified: String?

        public init(key: String, versionId: String? = nil, etag: String? = nil, lastModified: String? = nil) {
            self.key = key
            self.versionId = versionId
            self.etag = etag
            self.lastModified = lastModified
        }
    }

    /// How 1–200 objects are encrypted: remembered answers, else HEAD requests.
    public func encryptionCheck(
        connectionId: String, bucket: String, objects: [CheckedObject], refresh: Bool = false
    ) async throws -> EncryptionCheck {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var objects: [CheckedObject]
            var refresh: Bool?
        }
        return try await backend.call(
            "encryption.check",
            P(
                connectionId: connectionId, bucket: bucket, objects: objects, refresh: refresh ? true : nil))
    }

    /// Reads the object with `keyId`; `remember` makes it the key for it.
    public func encryptionVerify(
        connectionId: String, bucket: String, key: String, versionId: String?, keyId: String, remember: Bool
    ) async throws -> Encryption {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var key: String
            var versionId: String?
            var keyId: String
            var remember: Bool?
        }
        struct R: Decodable {
            var encryption: Encryption
        }
        let r: R = try await backend.call(
            "encryption.verify",
            P(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId, keyId: keyId,
                remember: remember ? true : nil))
        return r.encryption
    }

    // MARK: Versions

    public func objectListVersions(
        connectionId: String, bucket: String, prefix: String, key: String? = nil, pageToken: String? = nil,
        pageSize: Int? = nil
    ) async throws -> VersionPage {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var prefix: String
            var key: String?
            var pageToken: String?
            var pageSize: Int?
        }
        return try await backend.call(
            "object.listVersions",
            P(
                connectionId: connectionId, bucket: bucket, prefix: prefix, key: key, pageToken: pageToken, pageSize: pageSize))
    }

    public func objectListDeleted(
        connectionId: String, bucket: String, prefix: String, pageToken: String? = nil, pageSize: Int? = nil
    ) async throws -> DeletedPage {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var prefix: String
            var pageToken: String?
            var pageSize: Int?
        }
        return try await backend.call(
            "object.listDeleted",
            P(
                connectionId: connectionId, bucket: bucket, prefix: prefix, pageToken: pageToken, pageSize: pageSize))
    }

    public func objectRestore(connectionId: String, bucket: String, keys: [String], opId: String?) async throws -> RestoreResult {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var keys: [String]
            var opId: String?
        }
        return try await backend.call("object.restore", P(connectionId: connectionId, bucket: bucket, keys: keys, opId: opId))
    }

    public func objectDeleteVersion(connectionId: String, bucket: String, key: String, versionId: String) async throws {
        let _: Empty = try await backend.call(
            "object.deleteVersion",
            VersionParams(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId))
    }

    /// Deletes a version under a GOVERNANCE retention (S3).
    public func objectDeleteVersionBypass(connectionId: String, bucket: String, key: String, versionId: String) async throws {
        let _: Empty = try await backend.call(
            "object.deleteVersionBypass",
            VersionParams(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId))
    }

    /// Makes a version current again; the id of the new current version.
    public func objectPromoteVersion(
        connectionId: String, bucket: String, key: String, versionId: String, keyId: String? = nil
    ) async throws -> String {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var key: String
            var versionId: String
            var keyId: String?
        }
        struct R: Decodable {
            var versionId: String
        }
        let r: R = try await backend.call(
            "object.promoteVersion",
            P(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId, keyId: keyId))
        return r.versionId
    }

    // MARK: Object Lock of objects (S3)

    public func objectGetRetention(connectionId: String, bucket: String, key: String, versionId: String?) async throws -> Retention {
        try await backend.call(
            "object.getRetention",
            OptionalVersionParams(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId))
    }

    public func objectCheckRetention(
        connectionId: String, bucket: String, key: String, versionId: String?, _ change: RetentionChange
    ) async throws -> RetentionCheck {
        try await backend.call(
            "object.checkRetention",
            RetentionParams(
                target: OptionalVersionParams(connectionId: connectionId, bucket: bucket, key: key, versionId: versionId),
                change: change, confirmation: nil))
    }

    public func objectPutRetention(
        connectionId: String, bucket: String, key: String, versionId: String?, _ change: RetentionChange,
        confirmation: JSONValue?
    ) async throws {
        let _: Empty = try await backend.call(
            "object.putRetention",
            RetentionParams(
                target: OptionalVersionParams(connectionId: connectionId, bucket: bucket, key: key, versionId: versionId),
                change: change, confirmation: confirmation))
    }

    public func objectSetLegalHold(connectionId: String, bucket: String, key: String, versionId: String?, on: Bool) async throws {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var key: String
            var versionId: String?
            var on: Bool
        }
        let _: Empty = try await backend.call(
            "object.setLegalHold",
            P(
                connectionId: connectionId, bucket: bucket, key: key, versionId: versionId, on: on))
    }

    // MARK: Sync jobs

    public func jobList() async throws -> [Job] {
        let r: Items<Job> = try await backend.call("job.list")
        return r.items
    }

    public func jobGet(id: String) async throws -> Job {
        try await backend.call("job.get", IDParams(id: id))
    }

    public func jobDefaults() async throws -> JobDefaults {
        try await backend.call("job.defaults")
    }

    /// The first problem saving the job would meet (with `id`: as an update of it).
    public func jobValidate(_ input: JobInput, id: String? = nil) async throws -> JobCheck {
        try await backend.call("job.validate", WithID(id: id, input: input))
    }

    public func jobCreate(_ input: JobInput) async throws -> Job {
        try await backend.call("job.create", input)
    }

    public func jobUpdate(id: String, _ input: JobInput) async throws -> Job {
        try await backend.call("job.update", WithID(id: id, input: input))
    }

    public func jobDelete(id: String) async throws {
        let _: Empty = try await backend.call("job.delete", IDParams(id: id))
    }

    public func jobDryRun(id: String) async throws -> PlanSummary {
        try await backend.call("job.dryRun", IDParams(id: id))
    }

    /// Queues a run; a plan with a `confirmReason` needs `confirmDeletes` equal to its `delete`.
    public func jobRun(id: String, confirmDeletes: Int? = nil) async throws -> Job {
        struct P: Encodable {
            var id: String
            var confirmDeletes: Int?
        }
        return try await backend.call("job.run", P(id: id, confirmDeletes: confirmDeletes))
    }

    public func jobCancel(id: String) async throws {
        let _: Empty = try await backend.call("job.cancel", IDParams(id: id))
    }

    public func localStat(path: String, filters: JobFilters? = nil) async throws -> LocalStat {
        struct P: Encodable {
            var path: String
            var filters: JobFilters?
        }
        return try await backend.call("local.stat", P(path: path, filters: filters))
    }

    // MARK: Bucket administration (S3)

    public func bucketSetVersioning(connectionId: String, bucket: String, status: String) async throws {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var status: String
        }
        let _: Empty = try await backend.call("bucket.setVersioning", P(connectionId: connectionId, bucket: bucket, status: status))
    }

    public func bucketGetLifecycle(connectionId: String, bucket: String) async throws -> Lifecycle {
        try await backend.call("bucket.getLifecycle", BucketParams(connectionId: connectionId, bucket: bucket))
    }

    /// Saves every rule over the stored ones named by `revision`; rules left
    /// out are removed, `[]` removes the configuration.
    public func bucketPutLifecycle(connectionId: String, bucket: String, revision: String, rules: [LifecycleRule]) async throws
        -> LifecycleSaved
    {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var revision: String
            var rules: [LifecycleRule]
        }
        return try await backend.call(
            "bucket.putLifecycle", P(connectionId: connectionId, bucket: bucket, revision: revision, rules: rules))
    }

    public func bucketCheckLifecycleRule(connectionId: String, bucket: String, rule: LifecycleRule, tagsText: String?) async throws
        -> RuleCheck
    {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var rule: LifecycleRule
            var tagsText: String?
        }
        return try await backend.call(
            "bucket.checkLifecycleRule", P(connectionId: connectionId, bucket: bucket, rule: rule, tagsText: tagsText))
    }

    public func bucketGetObjectLock(connectionId: String, bucket: String) async throws -> ObjectLockConfig {
        try await backend.call("bucket.getObjectLock", BucketParams(connectionId: connectionId, bucket: bucket))
    }

    public func bucketCheckObjectLockDefault(
        connectionId: String, bucket: String, mode: String, days: Int?, years: Int?
    ) async throws -> ObjectLockDefaultCheck {
        try await backend.call(
            "bucket.checkObjectLockDefault",
            LockDefaultParams(
                connectionId: connectionId, bucket: bucket, mode: mode, days: days, years: years))
    }

    /// `mode` "" removes the default retention.
    public func bucketSetObjectLockDefault(connectionId: String, bucket: String, mode: String, days: Int?, years: Int?) async throws {
        let _: Empty = try await backend.call(
            "bucket.setObjectLockDefault",
            LockDefaultParams(
                connectionId: connectionId, bucket: bucket, mode: mode, days: days, years: years))
    }

    public func bucketGetPolicy(connectionId: String, bucket: String) async throws -> BucketPolicy {
        try await backend.call("bucket.getPolicy", BucketParams(connectionId: connectionId, bucket: bucket))
    }

    /// The new revision ("" when it could not be read back).
    public func bucketPutPolicy(
        connectionId: String, bucket: String, revision: String, policy: String, confirmRisks: JSONValue?
    ) async throws -> String {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var revision: String
            var policy: String
            var confirmRisks: JSONValue?
        }
        let r: Revision = try await backend.call(
            "bucket.putPolicy",
            P(
                connectionId: connectionId, bucket: bucket, revision: revision, policy: policy, confirmRisks: confirmRisks))
        return r.revision
    }

    public func bucketDeletePolicy(connectionId: String, bucket: String, revision: String) async throws -> String {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var revision: String
        }
        let r: Revision = try await backend.call("bucket.deletePolicy", P(connectionId: connectionId, bucket: bucket, revision: revision))
        return r.revision
    }

    public func bucketCheckPolicy(connectionId: String, bucket: String, policy: String) async throws -> PolicyCheck {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var policy: String
        }
        return try await backend.call("bucket.checkPolicy", P(connectionId: connectionId, bucket: bucket, policy: policy))
    }

    public func bucketPolicyTemplates(connectionId: String, bucket: String) async throws -> [PolicyTemplate] {
        let r: Items<PolicyTemplate> = try await backend.call(
            "bucket.policyTemplates", BucketParams(connectionId: connectionId, bucket: bucket))
        return r.items
    }

    /// The key grants of a policy text (the editor's, saved or not).
    public func bucketKeyGrants(connectionId: String, bucket: String, policy: String) async throws -> [KeyGrant] {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var policy: String
        }
        let r: Items<KeyGrant> = try await backend.call(
            "bucket.keyGrants", P(connectionId: connectionId, bucket: bucket, policy: policy))
        return r.items
    }

    public func bucketCheckKeyGrant(
        connectionId: String, bucket: String, values: [String: String], level: String
    ) async throws -> KeyGrantCheck {
        try await backend.call(
            "bucket.checkKeyGrant",
            KeyGrantRequest(connectionId: connectionId, bucket: bucket, values: values, level: level, policy: nil))
    }

    /// The policy text with the key's grant; nothing is saved.
    public func bucketAddKeyGrant(
        connectionId: String, bucket: String, policy: String, values: [String: String], level: String
    ) async throws -> String {
        let r: EditedPolicy = try await backend.call(
            "bucket.addKeyGrant",
            KeyGrantRequest(connectionId: connectionId, bucket: bucket, values: values, level: level, policy: policy))
        return r.policy
    }

    /// The policy text without the key's grants ("" when no statement is
    /// left); nothing is saved.
    public func bucketRemoveKeyGrant(
        connectionId: String, bucket: String, policy: String, principal: String
    ) async throws -> String {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var policy: String
            var principal: String
        }
        let r: EditedPolicy = try await backend.call(
            "bucket.removeKeyGrant",
            P(connectionId: connectionId, bucket: bucket, policy: policy, principal: principal))
        return r.policy
    }

    private struct KeyGrantRequest: Encodable {
        var connectionId: String
        var bucket: String
        var values: [String: String]
        var level: String
        var policy: String?
    }

    private struct EditedPolicy: Decodable {
        var policy: String
    }

    public func bucketListUploads(connectionId: String, bucket: String) async throws -> [MultipartUpload] {
        let r: Items<MultipartUpload> = try await backend.call(
            "bucket.listUploads", BucketParams(connectionId: connectionId, bucket: bucket))
        return r.items
    }

    /// What `bucketAbortUploads` with the same filter would abort now.
    public func bucketPlanAbortUploads(
        connectionId: String, bucket: String, uploads: [UploadRef]?, olderThanDays: Int?
    ) async throws -> AbortPlan {
        try await backend.call(
            "bucket.planAbortUploads",
            AbortParams(
                connectionId: connectionId, bucket: bucket, uploads: uploads, olderThanDays: olderThanDays, plan: nil))
    }

    public func bucketAbortUploads(
        connectionId: String, bucket: String, uploads: [UploadRef]?, olderThanDays: Int?, plan: String
    ) async throws -> AbortResult {
        try await backend.call(
            "bucket.abortUploads",
            AbortParams(
                connectionId: connectionId, bucket: bucket, uploads: uploads, olderThanDays: olderThanDays, plan: plan))
    }

    // MARK: Encryption overview

    /// One scan per prefix, one running at a time; `sample` examines `sampleSize` random objects.
    public func encryptionScanStart(
        connectionId: String, bucket: String, prefix: String, kind: String, sampleSize: Int?
    ) async throws -> EncryptionScan {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var prefix: String
            var kind: String
            var sampleSize: Int?
        }
        return try await backend.call(
            "encryption.scan.start",
            P(
                connectionId: connectionId, bucket: bucket, prefix: prefix, kind: kind, sampleSize: sampleSize))
    }

    public func encryptionScanCancel(id: String) async throws {
        let _: Empty = try await backend.call("encryption.scan.cancel", IDParams(id: id))
    }

    public func encryptionScanList() async throws -> [EncryptionScan] {
        let r: Items<EncryptionScan> = try await backend.call("encryption.scan.list")
        return r.items
    }

    /// What the remembered answers say about the prefix (not how many objects it has).
    public func encryptionSummary(connectionId: String, bucket: String, prefix: String) async throws -> EncryptionSummary {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var prefix: String
        }
        return try await backend.call("encryption.summary", P(connectionId: connectionId, bucket: bucket, prefix: prefix))
    }

    public func encryptionFind(
        connectionId: String, bucket: String, prefix: String, mode: String, after: String?, limit: Int?
    ) async throws -> EncryptionFound {
        struct P: Encodable {
            var connectionId: String
            var bucket: String
            var prefix: String
            var mode: String
            var after: String?
            var limit: Int?
        }
        return try await backend.call(
            "encryption.find",
            P(
                connectionId: connectionId, bucket: bucket, prefix: prefix, mode: mode, after: after, limit: limit))
    }
}

private struct IDParams: Encodable {
    var id: String
}

private struct SignInParams: Encodable {
    var signInId: String
}

private struct FolderParams: Encodable {
    var connectionId: String
    var bucket: String?
    var prefix: String
    var name: String
}

private struct BucketNameParams: Encodable {
    var connectionId: String
    var name: String
}

private struct BucketParams: Encodable {
    var connectionId: String
    var bucket: String
}

private struct VersionParams: Encodable {
    var connectionId: String
    var bucket: String
    var key: String
    var versionId: String
}

private struct OptionalVersionParams: Encodable {
    var connectionId: String
    var bucket: String
    var key: String
    var versionId: String?
}

/// The target, the change and the confirmation side by side, as one object.
private struct RetentionParams: Encodable {
    var target: OptionalVersionParams
    var change: RetentionChange
    var confirmation: JSONValue?

    func encode(to encoder: any Encoder) throws {
        try target.encode(to: encoder)
        try change.encode(to: encoder)
        enum K: String, CodingKey { case confirmation }
        var c = encoder.container(keyedBy: K.self)
        try c.encodeIfPresent(confirmation, forKey: .confirmation)
    }
}

/// `{id?, ...input}`.
private struct WithID<T: Encodable>: Encodable {
    var id: String?
    var input: T

    func encode(to encoder: any Encoder) throws {
        try input.encode(to: encoder)
        var c = encoder.container(keyedBy: IDKey.self)
        try c.encodeIfPresent(id, forKey: .id)
    }
}

private enum IDKey: String, CodingKey {
    case id
}

private struct Revision: Decodable {
    var revision: String
}

private struct LockDefaultParams: Encodable {
    var connectionId: String
    var bucket: String
    var mode: String
    var days: Int?
    var years: Int?
}

private struct AbortParams: Encodable {
    var connectionId: String
    var bucket: String
    var uploads: [UploadRef]?
    var olderThanDays: Int?
    var plan: String?
}
