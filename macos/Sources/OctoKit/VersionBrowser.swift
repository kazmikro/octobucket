import Foundation
import Observation
import OctoRPC

/// The versions of a folder (`object.listVersions`), grouped by key, or the
/// objects deleted under it (`object.listDeleted`), page by page (like the Qt
/// S3VersionModel and S3DeletedModel).
@MainActor
@Observable
public final class VersionBrowser {
    public enum Mode: String, Sendable {
        case versions, deleted
    }

    /// A key with its versions, newest first.
    public struct Group: Identifiable, Sendable {
        public var key: String
        public var versions: [ObjectVersion]
        public var id: String { key }

        /// The newest version is a delete marker: the object is deleted.
        public var deleted: Bool { versions.first?.isDeleteMarker ?? false }
    }

    public private(set) var mode = Mode.versions
    public private(set) var location: Location?
    public private(set) var folders: [String] = []
    public private(set) var groups: [Group] = []
    public private(set) var deleted: [DeletedObject] = []
    public private(set) var loading = false
    public private(set) var complete = false
    public private(set) var error: RPCError?
    /// Encryption found by checks, by version id key (`ObjectVersion.id`).
    public private(set) var encryption: [String: Encryption] = [:]

    public var versionCount: Int { groups.reduce(0) { $0 + $1.versions.filter { !$0.isDeleteMarker }.count } }
    public var markerCount: Int { groups.reduce(0) { $0 + $1.versions.filter(\.isDeleteMarker).count } }
    public var canLoadMore: Bool { nextToken != nil && !loading }

    @ObservationIgnored private let api: Api
    @ObservationIgnored private var nextToken: String?
    @ObservationIgnored private var generation = 0
    public static let pageSize = 1000
    public static let deletedPageSize = 200

    public init(api: Api) {
        self.api = api
    }

    public func open(_ loc: Location, mode: Mode) {
        location = loc
        self.mode = mode
        reload()
    }

    public func close() {
        generation += 1
        location = nil
        folders = []
        groups = []
        deleted = []
        encryption = [:]
        loading = false
    }

    public func reload() {
        guard let location else { return }
        generation += 1
        folders = []
        groups = []
        deleted = []
        encryption = [:]
        nextToken = nil
        complete = false
        error = nil
        fetch(location, token: nil, generation: generation)
    }

    public func loadMore() {
        guard canLoadMore, let location, let token = nextToken else { return }
        fetch(location, token: token, generation: generation)
    }

    public func group(_ key: String) -> Group? { groups.first { $0.key == key } }

    public func version(_ id: String) -> ObjectVersion? {
        for g in groups {
            if let v = g.versions.first(where: { $0.id == id }) {
                return v
            }
        }
        return nil
    }

    public func setEncryption(_ v: ObjectVersion, _ e: Encryption) {
        encryption[v.id] = e
    }

    /// Asks how the versions are encrypted (as remembered, else by HEAD).
    public func checkEncryption(_ versions: [ObjectVersion]) async {
        guard let loc = location, let bucket = loc.bucket else { return }
        let gen = generation
        let wanted = versions.filter { !$0.isDeleteMarker && $0.encryption == nil && encryption[$0.id] == nil }
        for batch in stride(from: 0, to: wanted.count, by: 200).map({ Array(wanted[$0..<min($0 + 200, wanted.count)]) }) {
            let objects = batch.map {
                Api.CheckedObject(key: $0.key, versionId: $0.versionId, etag: $0.etag, lastModified: $0.lastModifiedText)
            }
            guard let r = try? await api.encryptionCheck(connectionId: loc.connectionId, bucket: bucket, objects: objects),
                gen == generation
            else { return }
            for item in r.items {
                guard let e = item.encryption,
                    let v = batch.first(where: { $0.key == item.key && $0.versionId == item.versionId })
                else { continue }
                encryption[v.id] = e
            }
        }
    }

    private func fetch(_ loc: Location, token: String?, generation gen: Int) {
        guard let bucket = loc.bucket else { return }
        loading = true
        let mode = self.mode
        Task {
            do {
                switch mode {
                case .versions:
                    let page = try await api.objectListVersions(
                        connectionId: loc.connectionId, bucket: bucket, prefix: loc.prefix, pageToken: token,
                        pageSize: Self.pageSize)
                    guard gen == generation else { return }
                    add(page)
                    nextToken = page.nextToken.flatMap { $0.isEmpty ? nil : $0 }
                case .deleted:
                    let page = try await api.objectListDeleted(
                        connectionId: loc.connectionId, bucket: bucket, prefix: loc.prefix, pageToken: token,
                        pageSize: Self.deletedPageSize)
                    guard gen == generation else { return }
                    deleted.append(contentsOf: page.items ?? [])
                    nextToken = page.nextToken.flatMap { $0.isEmpty ? nil : $0 }
                }
                complete = nextToken == nil
                loading = false
            } catch {
                guard gen == generation else { return }
                loading = false
                let e = rpcError(error)
                if !e.isCanceled {
                    self.error = e
                }
            }
        }
    }

    private func add(_ page: VersionPage) {
        for p in page.prefixes ?? [] where !folders.contains(p) {
            folders.append(p)
        }
        for v in page.versions ?? [] {
            // A key's versions may go on in the next page.
            if let i = groups.lastIndex(where: { $0.key == v.key }) {
                groups[i].versions.append(v)
            } else {
                groups.append(Group(key: v.key, versions: [v]))
            }
        }
    }
}
