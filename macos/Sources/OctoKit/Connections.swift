import Foundation
import Observation
import OctoRPC

/// The saved connections, their profiles and their buckets, as the sidebar
/// shows them. Loaded again whenever the backend becomes ready.
@MainActor
@Observable
public final class Connections {
    public enum Load<T: Sendable>: Sendable {
        case loading
        case loaded(T)
        case failed(RPCError)

        public var value: T? {
            if case .loaded(let v) = self { return v }
            return nil
        }
    }

    public struct BucketKey: Hashable, Sendable {
        public var connectionId: String
        public var bucket: String

        public init(connectionId: String, bucket: String) {
            self.connectionId = connectionId
            self.bucket = bucket
        }
    }

    public private(set) var items: [Connection] = []
    public private(set) var loaded = false
    public private(set) var error: RPCError?
    /// A connections file of an earlier version was set aside.
    public private(set) var legacyIgnored = false
    /// The connection's profile without a bucket: its provider's matrix.
    public private(set) var profiles: [String: Load<Profile>] = [:]
    public private(set) var buckets: [String: Load<[Bucket]>] = [:]
    public private(set) var bucketInfo: [BucketKey: Load<BucketInfo>] = [:]
    /// A bucket's profile: the matrix checked against the bucket.
    public private(set) var bucketProfiles: [BucketKey: Load<Profile>] = [:]

    @ObservationIgnored private let api: Api

    public init(api: Api) {
        self.api = api
    }

    public func connection(_ id: String) -> Connection? {
        items.first { $0.id == id }
    }

    /// Lists the connections and loads their profiles; what was loaded before
    /// is dropped, as the backend may be another one.
    public func reload() async {
        profiles = [:]
        buckets = [:]
        bucketInfo = [:]
        bucketProfiles = [:]
        do {
            let list = try await api.connectionList()
            items = list.items
            legacyIgnored = list.legacyIgnored ?? false
            error = nil
        } catch {
            self.error = rpcError(error)
        }
        loaded = true
        await withTaskGroup(of: Void.self) { group in
            for c in items {
                group.addTask { await self.loadProfile(c.id) }
            }
        }
    }

    public func loadProfile(_ connectionId: String) async {
        profiles[connectionId] = .loading
        do {
            profiles[connectionId] = .loaded(try await api.connectionProfile(connectionId: connectionId))
        } catch {
            profiles[connectionId] = .failed(rpcError(error))
        }
    }

    public func loadBuckets(_ connectionId: String) async {
        if case .loading = buckets[connectionId] { return }
        buckets[connectionId] = .loading
        do {
            buckets[connectionId] = .loaded(try await api.bucketList(connectionId: connectionId))
        } catch {
            buckets[connectionId] = .failed(rpcError(error))
        }
    }

    /// Reads the bucket's settings and profile, once.
    public func loadBucket(_ key: BucketKey) async {
        guard bucketInfo[key] == nil else { return }
        bucketInfo[key] = .loading
        bucketProfiles[key] = .loading
        async let info = api.bucketInfo(connectionId: key.connectionId, bucket: key.bucket)
        async let profile = api.connectionProfile(connectionId: key.connectionId, bucket: key.bucket)
        do {
            bucketInfo[key] = .loaded(try await info)
        } catch {
            bucketInfo[key] = .failed(rpcError(error))
        }
        do {
            bucketProfiles[key] = .loaded(try await profile)
        } catch {
            bucketProfiles[key] = .failed(rpcError(error))
        }
    }

    /// Reads the bucket's settings and profile again (they changed).
    public func reloadBucket(_ key: BucketKey) async {
        bucketInfo[key] = nil
        bucketProfiles[key] = nil
        await loadBucket(key)
    }

    /// The profile that applies to `loc`: the bucket's when loaded, else the
    /// connection's.
    public func profile(for loc: Location) -> Profile? {
        if let b = loc.bucket,
            let p = bucketProfiles[BucketKey(connectionId: loc.connectionId, bucket: b)]?.value
        {
            return p
        }
        return profiles[loc.connectionId]?.value
    }
}

func rpcError(_ error: any Error) -> RPCError {
    error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
}
