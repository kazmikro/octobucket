import Foundation
import Observation
import OctoRPC

/// The saved customer keys (SSE-C), as `key.list` shows them.
@MainActor
@Observable
public final class Keys {
    public private(set) var items: [SSECKey] = []
    public private(set) var loaded = false
    public private(set) var error: RPCError?

    @ObservationIgnored private let api: Api

    public init(api: Api) {
        self.api = api
    }

    public func key(_ id: String?) -> SSECKey? {
        guard let id else { return nil }
        return items.first { $0.id == id }
    }

    public func reload() async {
        do {
            items = try await api.keyList().sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
            error = nil
        } catch {
            self.error = rpcError(error)
        }
        loaded = true
    }

    /// The text of a key file as `key.check` takes it (like the Qt
    /// KeyInspector): at most 4 KiB; a text file as it is (without a BOM,
    /// trimmed), any other file as base64 of its bytes. Nil for a file that
    /// cannot be read or is larger.
    public nonisolated static func readKeyFile(_ url: URL) -> String? {
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: url.path),
            let size = attrs[.size] as? Int, size <= 4096,
            var data = try? Data(contentsOf: url)
        else { return nil }
        if data.starts(with: [0xEF, 0xBB, 0xBF]) {
            data.removeFirst(3)
        }
        let text = data.allSatisfy { ($0 >= 0x20 && $0 < 0x7F) || $0 == 0x09 || $0 == 0x0A || $0 == 0x0D }
        guard text else { return data.base64EncodedString() }
        return String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
    }
}
