import Foundation

/// Splits the NDJSON stream of octod into lines ("\n", "\r\n" accepted).
struct LineFramer {
    /// Larger than any line octod writes; a longer one is dropped.
    static let maxLine = 64 << 20

    private var buffer = Data()
    private var discarding = false

    /// Appends a chunk and returns the complete lines in it, without their
    /// terminators. `overflowed` is set when a line longer than `maxLine` was
    /// dropped (from that point up to its end).
    mutating func append(_ chunk: Data) -> (lines: [Data], overflowed: Bool) {
        var lines: [Data] = []
        var overflowed = false
        var rest = chunk[...]
        while let nl = rest.firstIndex(of: UInt8(ascii: "\n")) {
            let part = rest[rest.startIndex..<nl]
            rest = rest[rest.index(after: nl)...]
            if discarding {
                discarding = false
                buffer.removeAll(keepingCapacity: true)
                continue
            }
            var line = buffer
            line.append(part)
            buffer.removeAll(keepingCapacity: true)
            if line.last == UInt8(ascii: "\r") {
                line.removeLast()
            }
            if !line.isEmpty {
                lines.append(line)
            }
        }
        if !discarding {
            buffer.append(rest)
            if buffer.count > Self.maxLine {
                buffer.removeAll()
                discarding = true
                overflowed = true
            }
        }
        return (lines, overflowed)
    }
}
