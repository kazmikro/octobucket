import Foundation
import Observation
import OctoRPC

/// Encryption scans (`encryption.scan.*`), as their notifications show them.
@MainActor
@Observable
public final class Scans {
    public private(set) var items: [EncryptionScan] = []

    @ObservationIgnored private let api: Api
    @ObservationIgnored private var listener: Task<Void, Never>?

    public init(api: Api) {
        self.api = api
        let stream = api.backend.notifications()
        listener = Task { [weak self] in
            for await n in stream where n.method == "encryption.scan" {
                guard let s = try? n.params(EncryptionScan.self) else { continue }
                self?.update(s)
            }
        }
    }

    /// The scan of a place: running, else its last outcome.
    public func scan(for loc: Location) -> EncryptionScan? {
        items.last { $0.connectionId == loc.connectionId && $0.bucket == loc.bucket && $0.prefix == loc.prefix }
    }

    public var running: Bool { items.contains(where: \.running) }

    public func resync() async {
        if let list = try? await api.encryptionScanList() {
            items = list
        }
    }

    public func start(_ loc: Location, sample: Int?) async throws {
        guard let b = loc.bucket else { return }
        update(
            try await api.encryptionScanStart(
                connectionId: loc.connectionId, bucket: b, prefix: loc.prefix,
                kind: sample == nil ? "full" : "sample", sampleSize: sample))
    }

    public func cancel(_ s: EncryptionScan) async throws {
        try await api.encryptionScanCancel(id: s.id)
    }

    func update(_ s: EncryptionScan) {
        if let i = items.firstIndex(where: { $0.id == s.id }) {
            items[i] = s
        } else {
            items.append(s)
        }
    }
}
