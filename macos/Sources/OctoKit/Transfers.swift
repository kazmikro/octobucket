import Foundation
import Observation
import OctoRPC

/// Uploads and downloads of this run of the app (like the Qt TransferModel):
/// rows follow `transfer.progress`; after a restart of the backend, which
/// knows none of the transfers before it, rows it does not list are kept as
/// lost, and those that were active as interrupted (`backendCrashed`).
@MainActor
@Observable
public final class Transfers {
    public struct Row: Identifiable, Sendable {
        public var transfer: Transfer
        /// The backend that ran it is gone.
        public var lost = false
        /// Bytes per second, smoothed.
        public var speed: Double = 0
        public var id: String { (lost ? "lost-" : "") + transfer.id }

        /// Interrupted by the end of the backend while it ran.
        public var interrupted: Bool { lost && transfer.error?.kind == RPCError.Kind.backendCrashed }
    }

    /// What an upload asked for left to the user: conflicts to decide on,
    /// what was skipped or refused.
    public struct UploadOutcome: Sendable {
        public var queued: Int
        /// Paths not queued because some of their keys exist (with `ask`).
        public var conflictPaths: [String]
        public var conflicts: [String]
        public var conflictsTruncated: Bool
        /// The storage cannot publish only-if-absent: uploading needs replace.
        public var requiresReplace: Bool
        public var skippedCounts: [String: Int]
        public var errors: [PathError]

        public var needsDecision: Bool { !conflictPaths.isEmpty || requiresReplace }
    }

    public private(set) var rows: [Row] = []
    /// Increases when an upload into a place ends, so its listing can be loaded again.
    public private(set) var finishedUploads: [Location: Int] = [:]

    public var active: [Row] { rows.filter { $0.transfer.active && !$0.lost } }
    public var activeCount: Int { active.count }

    /// Done part of what is active, 0…1; nil with nothing active.
    public var progress: Double? {
        let a = active
        guard !a.isEmpty else { return nil }
        let total = a.reduce(Int64(0)) { $0 + max($1.transfer.total, 0) }
        guard total > 0 else { return 0 }
        let done = a.reduce(Int64(0)) { $0 + $1.transfer.bytes }
        return min(1, Double(done) / Double(total))
    }

    public var speed: Double { active.reduce(0) { $0 + $1.speed } }
    public var hasEnded: Bool { rows.contains { $0.transfer.ended || $0.lost } }

    @ObservationIgnored private let api: Api
    @ObservationIgnored private var samples: [String: (at: Date, bytes: Int64)] = [:]
    @ObservationIgnored private var listener: Task<Void, Never>?

    public init(api: Api) {
        self.api = api
        let stream = api.backend.notifications()
        listener = Task { [weak self] in
            for await n in stream where n.method == "transfer.progress" {
                guard let t = try? n.params(Transfer.self) else { continue }
                self?.update(t)
            }
        }
    }

    /// The backend became ready (again): takes its list as the truth.
    public func resync() async {
        guard let list = try? await api.transferList() else { return }
        let known = Set(list.map(\.id))
        var kept: [Row] = []
        for var r in rows where !r.lost && !known.contains(r.transfer.id) {
            // A new backend starts its ids again: a row of the old one never
            // matches a new transfer.
            r.lost = true
            if r.transfer.active {
                r.transfer.active = false
                r.transfer.ended = true
                r.transfer.error = .backendCrashed()
            }
            kept.append(r)
        }
        kept.append(contentsOf: rows.filter(\.lost))
        rows = kept.sorted { ($0.transfer.started ?? .distantPast) < ($1.transfer.started ?? .distantPast) }
        for t in list {
            update(t)
        }
    }

    // MARK: Actions

    /// Uploads local files and folders into `loc` (one batch).
    public func upload(_ paths: [String], to loc: Location, onConflict: Api.OnConflict) async throws -> UploadOutcome {
        let r = try await api.transferUpload(
            connectionId: loc.connectionId, bucket: loc.bucket, prefix: loc.prefix, localPaths: paths,
            onConflict: onConflict)
        for t in r.items {
            update(t)
        }
        return UploadOutcome(
            queued: r.items.count, conflictPaths: r.conflictPaths ?? [],
            conflicts: r.conflicts ?? [], conflictsTruncated: r.conflictsTruncated ?? false,
            requiresReplace: r.requiresReplace ?? false,
            skippedCounts: r.skippedCounts ?? [:], errors: r.errors ?? [])
    }

    /// Downloads objects of `loc` into `folder`; the errors of those refused.
    public func download(
        keys: [String], from loc: Location, to folder: URL, versionId: String? = nil, keyId: String? = nil
    ) async -> [RPCError] {
        var errors: [RPCError] = []
        for key in keys {
            do {
                update(
                    try await api.transferDownload(
                        connectionId: loc.connectionId, bucket: loc.bucket, key: key, versionId: versionId,
                        folder: folder.path, keyId: keyId))
            } catch {
                errors.append(rpcError(error))
            }
        }
        return errors
    }

    /// Downloads folders (prefixes) of `loc` into `folder`; what was left out
    /// of them and the errors of those refused.
    public func downloadFolders(
        _ prefixes: [String], from loc: Location, to folder: URL
    ) async -> (skippedCounts: [String: Int], errors: [RPCError]) {
        var counts: [String: Int] = [:]
        var errors: [RPCError] = []
        for p in prefixes {
            do {
                let r = try await api.transferDownloadFolder(
                    connectionId: loc.connectionId, bucket: loc.bucket, prefix: p, folder: folder.path)
                for t in r.items {
                    update(t)
                }
                counts.merge(r.skippedCounts ?? [:], uniquingKeysWith: +)
            } catch {
                errors.append(rpcError(error))
            }
        }
        return (counts, errors)
    }

    public func cancel(_ row: Row) async {
        try? await api.transferCancel(id: row.transfer.id)
    }

    public func clearFinished() async {
        rows.removeAll(where: \.lost)
        guard let list = try? await api.transferClearFinished() else { return }
        let keep = Set(list.map(\.id))
        rows.removeAll { !keep.contains($0.transfer.id) }
        for t in list {
            update(t)
        }
    }

    // MARK: Internals

    func update(_ t: Transfer) {
        let now = Date()
        if let i = rows.firstIndex(where: { !$0.lost && $0.transfer.id == t.id }) {
            let wasActive = rows[i].transfer.active
            rows[i].speed = smoothed(rows[i], t, now)
            rows[i].transfer = t
            if wasActive, t.ended {
                uploadEnded(t)
            }
        } else {
            rows.append(Row(transfer: t))
            samples[t.id] = (now, t.bytes)
            if t.ended {
                uploadEnded(t)
            }
        }
    }

    /// Exponential smoothing of the rate, at most once a second.
    private func smoothed(_ r: Row, _ t: Transfer, _ now: Date) -> Double {
        guard t.active else { return 0 }
        guard let last = samples[t.id] else {
            samples[t.id] = (now, t.bytes)
            return r.speed
        }
        let dt = now.timeIntervalSince(last.at)
        guard dt >= 1 else { return r.speed }
        samples[t.id] = (now, t.bytes)
        let rate = Double(max(0, t.bytes - last.bytes)) / dt
        return r.speed == 0 ? rate : 0.5 * r.speed + 0.5 * rate
    }

    private func uploadEnded(_ t: Transfer) {
        samples[t.id] = nil
        guard t.kind == .upload else { return }
        var prefix = ""
        if let slash = t.key.lastIndex(of: "/") {
            prefix = String(t.key[...slash])
        }
        let loc = Location(
            connectionId: t.connectionId, bucket: (t.bucket ?? "").isEmpty ? nil : t.bucket,
            prefix: prefix)
        finishedUploads[loc, default: 0] += 1
    }
}
