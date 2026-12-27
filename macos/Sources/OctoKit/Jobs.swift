import Foundation
import Observation
import OctoRPC

/// The saved sync jobs, kept current by `job.event` and `job.removed`.
@MainActor
@Observable
public final class Jobs {
    public private(set) var items: [Job] = []
    public private(set) var loaded = false
    public private(set) var error: RPCError?

    /// Called when a run of a job ends (done or failed; not canceled), with
    /// the job as it ended: the app tells the user.
    @ObservationIgnored public var onRunFinished: ((Job) -> Void)?
    @ObservationIgnored private let api: Api
    @ObservationIgnored private var listener: Task<Void, Never>?

    public init(api: Api) {
        self.api = api
        let stream = api.backend.notifications()
        listener = Task { [weak self] in
            for await n in stream {
                switch n.method {
                case "job.event":
                    if let j = try? n.params(Job.self) {
                        self?.update(j)
                    }
                case "job.removed":
                    struct Removed: Decodable {
                        var id: String
                    }
                    if let r = try? n.params(Removed.self) {
                        self?.items.removeAll { $0.id == r.id }
                    }
                default:
                    break
                }
            }
        }
    }

    public func job(_ id: String?) -> Job? {
        guard let id else { return nil }
        return items.first { $0.id == id }
    }

    public var activeCount: Int { items.filter { $0.run?.active == true }.count }

    public func reload() async {
        do {
            items = try await api.jobList()
            error = nil
        } catch {
            self.error = rpcError(error)
        }
        loaded = true
    }

    func update(_ j: Job) {
        if let i = items.firstIndex(where: { $0.id == j.id }) {
            let was = items[i].run?.active == true
            items[i] = j
            if was, let state = j.run?.state, state == "done" || state == "failed" {
                onRunFinished?(j)
            }
        } else {
            items.append(j)
        }
    }

    /// A job saved or run by this client: shown at once, before its event.
    public func put(_ j: Job) {
        update(j)
    }
}
