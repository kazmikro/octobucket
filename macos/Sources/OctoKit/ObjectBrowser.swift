import Foundation
import Observation
import OctoRPC

/// A place in a connection: a folder (`prefix`, "" for the top) of a bucket,
/// or of the connection itself when it is addressed by paths (`bucket` nil).
public struct Location: Hashable, Sendable, Identifiable {
    public var connectionId: String
    public var bucket: String?
    public var prefix: String

    public init(connectionId: String, bucket: String?, prefix: String = "") {
        self.connectionId = connectionId
        self.bucket = bucket
        self.prefix = prefix
    }

    public var id: String { [connectionId, bucket ?? "", prefix].joined(separator: "\n") }

    /// The folder above, nil at the top.
    public var parent: Location? {
        guard !prefix.isEmpty else { return nil }
        var p = Location(connectionId: connectionId, bucket: bucket)
        let trimmed = prefix.dropLast()
        if let slash = trimmed.lastIndex(of: "/") {
            p.prefix = String(trimmed[...slash])
        }
        return p
    }

    public func child(_ folderKey: String) -> Location {
        Location(connectionId: connectionId, bucket: bucket, prefix: folderKey)
    }
}

/// The listing of one folder (`object.list`), page by page as the view
/// scrolls. What it keeps of the backend's rules (docs/rpc.md, Objects):
/// folders first, names in the order the backend lists them, and any other
/// order only once the listing is complete.
@MainActor
@Observable
public final class ObjectBrowser {
    public struct Row: Identifiable, Hashable, Sendable {
        /// The key, or the folder's prefix (ending in "/").
        public var id: String
        public var name: String
        public var isFolder: Bool
        public var size: Int64?
        public var modified: Date?
        public var storageClass: String?
        public var encryption: Encryption?
        public var etag: String?
        var modifiedText: String?
        /// The position in the backend's order.
        var seq: Int
    }

    public enum SortKey: String, Sendable {
        case name, modified, size, storageClass
    }

    public struct Sort: Hashable, Sendable {
        public var key: SortKey
        public var ascending: Bool

        public init(key: SortKey, ascending: Bool) {
            self.key = key
            self.ascending = ascending
        }

        public static let byName = Sort(key: .name, ascending: true)
    }

    public static let pageSize = 1000
    /// Folders whose listing is kept for going back to them.
    public static let cacheSize = 20

    public private(set) var location: Location?
    /// The rows in the order shown.
    public private(set) var rows: [Row] = []
    public private(set) var complete = false
    public private(set) var loading = false
    /// The rows are still those of the previous place: a view dims them and
    /// does not act on them until the first page of the new one arrives.
    public private(set) var stale = false
    public private(set) var error: RPCError?
    public private(set) var search = ""
    /// Key list mode: the objects of a list from the root (docs/rpc.md
    /// `object.list` `list`), loaded whole; `missing` gathers the lines that
    /// found nothing.
    public private(set) var keyList = ""
    public private(set) var missing: [String] = []
    /// The order shown. Any order but by name needs the whole listing: until
    /// it is complete the sort goes back to by name, ascending (the backend's
    /// order); rows of later pages would otherwise land among those shown.
    public private(set) var sort = Sort.byName
    /// The row to select after going up: the folder just left.
    public private(set) var focusKey: String?

    public var folderCount: Int { rows.lazy.filter(\.isFolder).count }
    public var objectCount: Int { rows.count - folderCount }
    public var loadedBytes: Int64 { rows.reduce(0) { $0 + ($1.size ?? 0) } }
    public var canLoadMore: Bool { nextToken != nil && !loading && !stale }

    /// Objects whose encryption check failed: not asked again until a reload.
    public private(set) var encryptionFailed: Set<String> = []
    /// Objects of the listing whose encryption is known.
    public var encryptionKnown: Int { rows.lazy.filter { !$0.isFolder && $0.encryption != nil }.count }

    @ObservationIgnored private var encryptionWanted: Set<String> = []
    @ObservationIgnored private var encryptionAsked: Set<String> = []
    @ObservationIgnored private var encryptionFlush: Task<Void, Never>?
    /// The wait that gathers rows shown before asking about them.
    @ObservationIgnored public var encryptionDelay: Duration = .milliseconds(150)
    @ObservationIgnored private let api: Api
    @ObservationIgnored private var listed: [Row] = []
    @ObservationIgnored private var nextToken: String?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var cache: [Location: Cached] = [:]
    @ObservationIgnored private var cacheOrder: [Location] = []

    private struct Cached {
        var rows: [Row]
        var complete: Bool
    }

    public init(api: Api) {
        self.api = api
    }

    /// Opens `loc`; `focus` is the row to select once it is listed.
    public func open(_ loc: Location, focus: String? = nil) {
        let moved = loc != location
        location = loc
        focusKey = focus
        if moved {
            search = ""
            keyList = ""
        }
        load(showCached: moved)
    }

    public func reload() {
        load(showCached: false)
    }

    /// Lists only what goes on with `text` (at any depth, docs/rpc.md `search`).
    public func setSearch(_ text: String) {
        guard text != search else { return }
        search = text
        keyList = ""
        load(showCached: false)
    }

    public func setKeyList(_ text: String) {
        guard text != keyList else { return }
        keyList = text
        search = ""
        load(showCached: false)
    }

    public func setSort(_ s: Sort) {
        sort = s
        keepSortable()
        rows = sorted(listed)
    }

    public func loadMore() {
        guard canLoadMore, let location, let token = nextToken else { return }
        fetch(location, token: token, generation: generation)
    }

    /// Shows nothing (the connection shown was deleted).
    public func close() {
        generation += 1
        location = nil
        listed = []
        rows = []
        nextToken = nil
        complete = false
        loading = false
        stale = false
        error = nil
        search = ""
        keyList = ""
        missing = []
    }

    /// Forgets every listing kept, e.g. after the connection changed.
    public func clearCache() {
        cache = [:]
        cacheOrder = []
    }

    // MARK: Encryption

    /// Asks how the objects shown are encrypted (`encryption.check`), once
    /// each, in batches: what a listing remembers comes with it already.
    public func checkEncryption(_ ids: some Sequence<String>) {
        guard let loc = location, loc.bucket != nil, !stale else { return }
        for id in ids {
            guard let r = rows.first(where: { $0.id == id }), !r.isFolder, r.encryption == nil,
                !encryptionFailed.contains(id), !encryptionAsked.contains(id)
            else { continue }
            encryptionWanted.insert(id)
        }
        guard !encryptionWanted.isEmpty, encryptionFlush == nil else { return }
        let gen = generation
        encryptionFlush = Task {
            try? await Task.sleep(for: encryptionDelay)
            encryptionFlush = nil
            guard gen == generation else { return }
            await askEncryption(loc, generation: gen)
        }
    }

    /// What another read found (the inspector, a verify with a key).
    public func setEncryption(_ id: String, _ e: Encryption) {
        if let i = rows.firstIndex(where: { $0.id == id }) {
            rows[i].encryption = e
        }
        if let i = listed.firstIndex(where: { $0.id == id }) {
            listed[i].encryption = e
        }
    }

    private func askEncryption(_ loc: Location, generation gen: Int) async {
        guard let bucket = loc.bucket else { return }
        let ids = Array(encryptionWanted.prefix(200))
        encryptionWanted.subtract(ids)
        encryptionAsked.formUnion(ids)
        let objects = ids.compactMap { id in rows.first { $0.id == id } }.map {
            Api.CheckedObject(key: $0.id, etag: $0.etag, lastModified: $0.modifiedText)
        }
        do {
            let r = try await api.encryptionCheck(connectionId: loc.connectionId, bucket: bucket, objects: objects)
            guard gen == generation else { return }
            for item in r.items {
                if let e = item.encryption {
                    setEncryption(item.key, e)
                } else if item.error != nil {
                    encryptionFailed.insert(item.key)
                }
            }
        } catch {
            guard gen == generation else { return }
            // A canceled batch may be asked again; another error is not.
            if rpcError(error).isCanceled {
                encryptionAsked.subtract(ids)
            } else {
                encryptionFailed.formUnion(ids)
            }
        }
        encryptionAsked.subtract(ids)
        if !encryptionWanted.isEmpty {
            await askEncryption(loc, generation: gen)
        }
    }

    public func row(_ id: String) -> Row? {
        stale ? nil : rows.first { $0.id == id }
    }

    // MARK: Internals

    private func load(showCached: Bool) {
        guard let location else { return }
        generation += 1
        error = nil
        encryptionWanted = []
        encryptionAsked = []
        encryptionFailed = []
        encryptionFlush?.cancel()
        encryptionFlush = nil
        nextToken = nil
        missing = []
        if showCached, search.isEmpty, keyList.isEmpty, let c = cache[location] {
            touch(location)
            listed = c.rows
            complete = c.complete
            stale = false
            rows = sorted(listed)
        } else {
            // The previous rows stay until the first page replaces them.
            stale = !rows.isEmpty
            complete = false
        }
        keepSortable()
        fetch(location, token: nil, generation: generation)
    }

    private func fetch(_ loc: Location, token: String?, generation gen: Int) {
        loading = true
        let params = Api.ObjectListParams(
            connectionId: loc.connectionId, bucket: loc.bucket, prefix: loc.prefix,
            search: search.isEmpty ? nil : search, list: keyList.isEmpty ? nil : keyList,
            pageToken: token, pageSize: Self.pageSize)
        Task {
            do {
                let page = try await api.objectList(params)
                guard gen == generation else { return }
                received(page, at: loc, first: token == nil)
            } catch {
                guard gen == generation else { return }
                loading = false
                let e = error as? RPCError ?? RPCError(message: "\(error)", kind: RPCError.Kind.internal)
                if e.isCanceled { return }
                self.error = e
                if token == nil {
                    listed = []
                    rows = []
                    stale = false
                    complete = false
                }
            }
        }
    }

    private func received(_ page: ObjectPage, at loc: Location, first: Bool) {
        // A key list is from the root.
        let base = keyList.isEmpty ? loc.prefix : ""
        let folders = (page.prefixes ?? []).map { p in
            Row(id: p, name: Self.name(of: p, in: base), isFolder: true, seq: 0)
        }
        let objects = (page.objects ?? []).map { o in
            Row(
                id: o.key, name: Self.name(of: o.key, in: base), isFolder: false, size: o.size,
                modified: o.lastModified, storageClass: o.storageClass.flatMap { $0.isEmpty ? nil : $0 },
                encryption: o.encryption, etag: o.etag, modifiedText: o.lastModifiedText, seq: 0)
        }
        if first {
            listed = folders + objects
        } else {
            // New folders go after the folders already listed, objects at the end.
            let split = listed.firstIndex { !$0.isFolder } ?? listed.count
            listed.insert(contentsOf: folders, at: split)
            listed.append(contentsOf: objects)
        }
        for i in listed.indices {
            listed[i].seq = i
        }
        nextToken = page.nextToken.flatMap { $0.isEmpty ? nil : $0 }
        complete = page.complete
        keepSortable()
        loading = false
        stale = false
        rows = sorted(listed)
        missing.append(contentsOf: page.missing ?? [])
        if search.isEmpty, keyList.isEmpty {
            remember(loc, Cached(rows: listed, complete: complete))
        }
        // A key list is loaded whole: it is bounded, a page may hold only
        // missing lines, and selecting all of it is what it is for.
        if !keyList.isEmpty, let token = nextToken {
            fetch(loc, token: token, generation: generation)
        }
    }

    private func keepSortable() {
        if !complete && sort != .byName {
            sort = .byName
        }
    }

    private func sorted(_ rows: [Row]) -> [Row] {
        let s = sort
        let less: (Row, Row) -> Bool
        switch s.key {
        case .name:
            less = { $0.seq < $1.seq }
        case .modified:
            less = { ($0.modified ?? .distantPast) < ($1.modified ?? .distantPast) }
        case .size:
            less = { ($0.size ?? 0) < ($1.size ?? 0) }
        case .storageClass:
            less = { ($0.storageClass ?? "") < ($1.storageClass ?? "") }
        }
        return rows.sorted { a, b in
            if a.isFolder != b.isFolder {
                return a.isFolder
            }
            // Ties keep the backend's order, whatever the direction.
            if less(a, b) { return s.ascending }
            if less(b, a) { return !s.ascending }
            return a.seq < b.seq
        }
    }

    private func remember(_ loc: Location, _ c: Cached) {
        cache[loc] = c
        touch(loc)
        while cacheOrder.count > Self.cacheSize {
            cache[cacheOrder.removeFirst()] = nil
        }
    }

    private func touch(_ loc: Location) {
        cacheOrder.removeAll { $0 == loc }
        cacheOrder.append(loc)
    }

    static func name(of key: String, in prefix: String) -> String {
        var name = key.hasPrefix(prefix) ? String(key.dropFirst(prefix.count)) : key
        if name.hasSuffix("/") {
            name.removeLast()
        }
        // The marker of a folder named "" (a key ending in "//") shows as "/".
        return name.isEmpty ? "/" : name
    }
}
