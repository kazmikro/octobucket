import Foundation
import Observation
import OctoRPC

/// Copies and moves in the background (`copy.*`), as their `copy`
/// notifications show them; a restarted backend lists its own again.
@MainActor
@Observable
public final class Copies {
    public private(set) var items: [Copy] = []
    /// Increases when a copy into a place ends, so its listing can be loaded again.
    public private(set) var finished: [Location: Int] = [:]

    public var running: [Copy] { items.filter(\.running) }

    @ObservationIgnored private let api: Api
    @ObservationIgnored private var listener: Task<Void, Never>?

    public init(api: Api) {
        self.api = api
        let stream = api.backend.notifications()
        listener = Task { [weak self] in
            for await n in stream where n.method == "copy" {
                guard let c = try? n.params(Copy.self) else { continue }
                self?.update(c)
            }
        }
    }

    public func resync() async {
        guard let list = try? await api.copyList() else { return }
        items = list
    }

    /// The first problem `start` would refuse the copy for, nil when none.
    public func check(_ input: CopyInput) async throws -> CheckResult {
        try await api.copyCheck(input)
    }

    /// Starts the copy; with `ask`, the existing destination keys come back
    /// instead (nothing started).
    public func start(_ input: CopyInput, onConflict: Api.OnConflict) async throws -> CopyStart {
        let r = try await api.copyStart(input, onConflict: onConflict)
        if let c = r.copy {
            update(c)
        }
        return r
    }

    public func cancel(_ c: Copy) async throws {
        try await api.copyCancel(id: c.id)
    }

    public func clearFinished() {
        items.removeAll { !$0.running }
    }

    func update(_ c: Copy) {
        if let i = items.firstIndex(where: { $0.id == c.id }) {
            let was = items[i].running
            items[i] = c
            if was && !c.running {
                ended(c)
            }
        } else {
            items.append(c)
            if !c.running {
                ended(c)
            }
        }
    }

    private func ended(_ c: Copy) {
        finished[c.destination, default: 0] += 1
        if c.mode == .move {
            let src = Location(
                connectionId: c.connectionId, bucket: (c.bucket ?? "").isEmpty ? nil : c.bucket,
                prefix: c.prefix ?? "")
            finished[src, default: 0] += 1
        }
    }
}
