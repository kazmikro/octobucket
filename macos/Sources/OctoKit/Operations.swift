import Foundation
import Observation
import OctoRPC

/// Progress of the long calls given an `opId` (`object.delete`,
/// `object.restore`, `bucket.delete`), from `operation.progress`.
@MainActor
@Observable
public final class Operations {
    public private(set) var progress: [String: OperationProgress] = [:]

    @ObservationIgnored private var listener: Task<Void, Never>?

    public init(api: Api) {
        let stream = api.backend.notifications()
        listener = Task { [weak self] in
            for await n in stream where n.method == "operation.progress" {
                guard let p = try? n.params(OperationProgress.self) else { continue }
                self?.progress[p.opId] = p
            }
        }
    }

    /// A new id for a call.
    public func start() -> String {
        let id = UUID().uuidString
        progress[id] = OperationProgress(opId: id, done: 0, total: -1)
        return id
    }

    public func end(_ id: String) {
        progress[id] = nil
    }
}
