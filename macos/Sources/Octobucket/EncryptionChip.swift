import OctoKit
import SwiftUI

/// How an object is encrypted, as the design's column shows it: a chip by
/// the mode, with the name of the saved key where there is one.
struct EncryptionChip: View {
    let encryption: Encryption?
    /// Passed in, not from the environment: SwiftUI updates the chip in a table
    /// cell the table has let go (the column of a bucket after opening a
    /// connection), where the window's environment is gone.
    let keys: Keys
    var failed = false
    var selected = false

    var body: some View {
        let (text, look) = describe()
        Group {
            switch look {
            case .tone(let t): StatusChip(text, tone: t, selected: selected)
            case .plain: StatusChip(text, variant: .plain, selected: selected)
            case .unchecked: StatusChip(text, variant: .outlined, selected: selected)
            }
        }
        .help(text)
    }

    private enum Look {
        case tone(Tone), plain, unchecked
    }

    private func describe() -> (String, Look) {
        if failed {
            return (String(localized: "Could not check"), .unchecked)
        }
        guard let e = encryption else {
            return (String(localized: "Not checked"), .unchecked)
        }
        let keyName = keys.key(e.keyId)?.name
        switch e.mode {
        case "sseC": return (keyName.map { "SSE-C · \($0)" } ?? "SSE-C", .tone(.success))
        case "sseCNoKey": return (String(localized: "SSE-C · key needed"), .tone(.warning))
        case "sseCKeyMismatch": return (String(localized: "SSE-C · key does not fit"), .tone(.warning))
        case "sseS3": return ("SSE-S3", .tone(.info))
        case "sseKms": return ("SSE-KMS", .tone(.info))
        case "notDetected": return (String(localized: "Not detected"), .plain)
        default: return (String(localized: "Unknown"), .unchecked)
        }
    }
}
