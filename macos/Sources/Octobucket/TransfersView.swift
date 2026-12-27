import AppKit
import OctoKit
import OctoRPC
import SwiftUI

/// The toolbar button of transfers: progress of what is active, and the list
/// in a popover (design: "Transfers: 2 active, 62%").
struct TransfersButton: View {
    /// Passed in, not from the environment: toolbar items are hosted apart
    /// (the overflow menu, a window under a sheet) without the window's environment.
    let model: AppModel
    @State private var shown = false

    var body: some View {
        let t = model.transfers
        Button {
            shown.toggle()
        } label: {
            if !model.copies.running.isEmpty && t.progress == nil {
                ProgressView()
                    .controlSize(.small)
            } else if let p = t.progress {
                ProgressView(value: p)
                    .progressViewStyle(.circular)
                    .controlSize(.small)
            } else {
                Label("Transfers", systemImage: "arrow.up.arrow.down")
            }
        }
        .help(help)
        .accessibilityLabel(help)
        .popover(isPresented: $shown, arrowEdge: .bottom) {
            TransfersList()
                .environment(model)
        }
    }

    private var help: String {
        let t = model.transfers
        guard let p = t.progress else {
            return model.copies.running.isEmpty
                ? String(localized: "No transfers")
                : String(localized: "Only server-side copies are running")
        }
        return String(
            AttributedString(
                localized:
                    "Transfers: ^[\(t.activeCount) active](inflect: true), \(Int(p * 100))%"
            ).characters)
    }
}

private struct TransfersList: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let t = model.transfers
        VStack(spacing: 0) {
            HStack {
                Text("Transfers")
                    .font(.headline)
                Spacer()
                if t.speed > 0 {
                    Text("\(Int64(t.speed).formatted(.byteCount(style: .file)))/s")
                        .foregroundStyle(.secondary)
                        .monospacedDigit()
                }
                Button("Clear Finished") {
                    model.copies.clearFinished()
                    Task { await t.clearFinished() }
                }
                .controlSize(.small)
                .disabled(!t.hasEnded && !model.copies.items.contains { !$0.running })
            }
            .padding(12)
            Divider()
            if t.rows.isEmpty && model.copies.items.isEmpty {
                Text("No transfers yet.")
                    .foregroundStyle(.secondary)
                    .frame(maxWidth: .infinity, minHeight: 160)
            } else {
                List {
                    if !model.copies.items.isEmpty {
                        Section {
                            ForEach(model.copies.items.reversed()) { c in
                                CopyRow(model: model, copy: c)
                            }
                        } header: {
                            Text("Copies and Moves").font(.sectionHeader).foregroundStyle(.secondary)
                        }
                    }
                    if !t.rows.isEmpty {
                        Section {
                            ForEach(t.rows.reversed()) { row in
                                TransferRow(model: model, row: row)
                            }
                        } header: {
                            Text("Uploads and Downloads").font(.sectionHeader).foregroundStyle(.secondary)
                        }
                    }
                }
                .listStyle(.plain)
                .frame(height: 335)
            }
        }
        .frame(width: 420)
    }
}

private struct TransferRow: View {
    /// Passed in: table cells and list rows are hosted apart from the window's environment.
    let model: AppModel
    let row: Transfers.Row

    var body: some View {
        let t = row.transfer
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: t.kind == .upload ? "arrow.up.circle" : "arrow.down.circle")
                .font(.system(size: 20))
                .foregroundStyle(t.error != nil ? AnyShapeStyle(.red) : AnyShapeStyle(.tint))
                .accessibilityLabel(t.kind == .upload ? "Upload" : "Download")
            VStack(alignment: .leading, spacing: 3) {
                Text(name)
                    .lineLimit(1)
                    .truncationMode(.middle)
                if t.active {
                    ThinProgress(value: t.total > 0 ? Double(t.bytes) / Double(t.total) : 0)
                }
                Text(status)
                    .font(.note)
                    .foregroundStyle(t.error != nil ? AnyShapeStyle(Palette.dangerText) : AnyShapeStyle(.secondary))
                    .lineLimit(2)
            }
            Spacer(minLength: 0)
            if t.active && !row.lost {
                Button {
                    Task { await model.transfers.cancel(row) }
                } label: {
                    Image(systemName: "xmark").frame(width: 24, height: 24).contentShape(Rectangle())
                }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Cancel")
                .accessibilityLabel("Cancel")
            } else if t.kind == .download, t.state == "done" {
                Button {
                    NSWorkspace.shared.activateFileViewerSelecting([URL(fileURLWithPath: t.localPath)])
                } label: {
                    Image(systemName: "magnifyingglass.circle")
                }
                .buttonStyle(.borderless)
                .help("Show in Finder")
                .accessibilityLabel("Show in Finder")
            }
        }
        .padding(.vertical, 4)
    }

    private var name: String {
        let t = row.transfer
        return t.kind == .upload ? t.key : (t.localPath as NSString).lastPathComponent
    }

    private var status: String {
        let t = row.transfer
        if row.interrupted {
            return String(localized: "Interrupted: the backend stopped")
        }
        if let e = t.error {
            return BackendTexts.errorText(e)
        }
        let size = t.total > 0 ? t.total.formatted(.byteCount(style: .file)) : ""
        if t.active {
            if let until = t.waitingUntil {
                return String(localized: "The storage asked to wait until \(until.formatted(date: .omitted, time: .standard))")
            }
            let done = t.bytes.formatted(.byteCount(style: .file))
            var s = String(localized: "\(done) of \(size)")
            if row.speed > 0 {
                s += " · " + "\(Int64(row.speed).formatted(.byteCount(style: .file)))/s"
            }
            return s
        }
        switch t.state {
        case "done": return t.kind == .upload ? String(localized: "Uploaded · \(size)") : String(localized: "Downloaded · \(size)")
        case "canceled": return String(localized: "Canceled")
        default: return t.state
        }
    }
}

/// Existing files held back an upload or a copy: skip them, replace them,
/// or nothing.
struct ConflictSheet: View {
    @Environment(\.dismiss) private var dismiss
    let request: AppModel.ConflictRequest

    var body: some View {
        let r = request
        SheetScaffold(
            r.requiresReplace && r.conflicts.isEmpty
                ? String(localized: "Replace Files Here?") : String(localized: "Some Files Exist Already")
        ) {
            if r.requiresReplace {
                Text(
                    "This storage cannot add a file only where none exists yet: going on writes over any file of the same name, also one that appears meanwhile."
                )
                .fixedSize(horizontal: false, vertical: true)
            }
            if !r.conflicts.isEmpty {
                Text(
                    String(
                        AttributedString(
                            localized:
                                "^[\(r.conflicts.count) object](inflect: true) exist already:"
                        ).characters))
                if r.truncated {
                    Text("The list is shortened.").noteText()
                }
                List(r.conflicts, id: \.self) { key in
                    Text(key)
                        .font(.callout.monospaced())
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                .frame(minHeight: 110, idealHeight: 160, maxHeight: 160)
                .listStyle(.bordered)
            }
            if r.queued > 0 {
                Text(String(AttributedString(localized: "The other ^[\(r.queued) file](inflect: true) are uploading.").characters))
                    .foregroundStyle(.secondary)
            }
        } leading: {
            Button("Cancel", role: .cancel) { dismiss() }
                .keyboardShortcut(.cancelAction)
        } buttons: {
            if !r.requiresReplace {
                Button("Skip Existing") { answer(.skip) }
                    .keyboardShortcut(.defaultAction)
            }
            Button("Replace", role: .destructive) { answer(.replace) }
                .dangerSecondary()
        }
    }

    private func answer(_ a: Api.OnConflict) {
        let decide = request.decide
        dismiss()
        Task { await decide(a) }
    }
}

private struct CopyRow: View {
    let model: AppModel
    let copy: Copy

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            Image(systemName: copy.mode == .move ? "arrow.right" : "doc.on.doc")
                .font(.system(size: 20))
                .foregroundStyle(copy.failed > 0 || copy.state == "failed" ? AnyShapeStyle(.red) : AnyShapeStyle(.tint))
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 3) {
                Text(title)
                    .lineLimit(1)
                    .truncationMode(.tail)
                if copy.running {
                    ThinProgress(value: Double(copy.copied + copy.failed) / Double(max(copy.total, 1)))
                }
                Text(status)
                    .font(.note)
                    .foregroundStyle(
                        copy.failed > 0 || copy.state == "failed" ? AnyShapeStyle(Palette.dangerText) : AnyShapeStyle(.secondary)
                    )
                    .lineLimit(3)
            }
            Spacer(minLength: 0)
            if copy.running {
                Button {
                    Task { try? await model.copies.cancel(copy) }
                } label: {
                    Image(systemName: "xmark").frame(width: 24, height: 24).contentShape(Rectangle())
                }
                .buttonStyle(.borderless)
                .foregroundStyle(.secondary)
                .help("Stop")
                .accessibilityLabel("Stop")
            }
        }
        .padding(.vertical, 4)
    }

    private var title: String {
        let dest = copy.destination
        let place = [dest.bucket, dest.prefix.isEmpty ? nil : dest.prefix].compactMap { $0 }.joined(separator: "/")
        let target = place.isEmpty ? (model.connections.connection(dest.connectionId)?.name ?? "") : place
        return copy.mode == .move ? String(localized: "Moving to \(target)") : String(localized: "Copying to \(target)")
    }

    private var status: String {
        if copy.state == "failed" {
            return copy.message ?? String(localized: "Failed")
        }
        var parts = [String(localized: "\(copy.copied) of \(copy.total)")]
        if copy.skipped > 0 { parts.append(String(localized: "\(copy.skipped) skipped")) }
        if copy.failed > 0 { parts.append(String(localized: "\(copy.failed) failed")) }
        if copy.kept > 0 { parts.append(String(localized: "\(copy.kept) copied but not removed")) }
        if copy.state == "canceled" { parts.append(String(localized: "stopped")) }
        if let e = copy.errors?.first {
            parts.append(e.key + ": " + (e.detail.flatMap { BackendTexts.detail($0) } ?? e.message))
        }
        return parts.joined(separator: " · ")
    }
}
