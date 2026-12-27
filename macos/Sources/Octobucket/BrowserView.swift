import OctoKit
import OctoRPC
import SwiftUI

extension ObjectBrowser.Row {
    // Table columns sort by Comparable values; the browser does the sorting.
    var sortModified: Date { modified ?? .distantPast }
    var sortSize: Int64 { size ?? 0 }
    var sortClass: String { storageClass ?? "" }
}

struct BrowserView: View {
    typealias Row = ObjectBrowser.Row

    @Environment(AppModel.self) private var model
    @State private var sortOrder = [KeyPathComparator(\Row.name)]
    @State private var dropTargeted = false

    var body: some View {
        @Bindable var model = model
        let browser = model.browser
        let showClass = model.profile?.offers("storageClasses") ?? false
        let showEncryption = browser.location?.bucket != nil
        ScrollViewReader { proxy in
            Table(of: Row.self, selection: $model.selection, sortOrder: $sortOrder) {
                TableColumn("Name", value: \Row.name) { row in
                    Label {
                        Text(row.name)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    } icon: {
                        ObjectIcon(isFolder: row.isFolder)
                    }
                    .opacity(model.isCut(row.id) ? 0.45 : 1)
                    .onAppear {
                        if row.id == browser.rows.last?.id {
                            browser.loadMore()
                        }
                        if showEncryption {
                            browser.checkEncryption([row.id])
                        }
                    }
                }
                .width(min: 200, ideal: 420)
                TableColumn("Modified", value: \Row.sortModified) { row in
                    Text(row.modified.map { Formats.date($0) } ?? "—")
                        .foregroundStyle(.secondary)
                }
                .width(min: 120, ideal: 170)
                TableColumn("Size", value: \Row.sortSize) { row in
                    Text(row.size.map { $0.formatted(.byteCount(style: .file)) } ?? "—")
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .trailing)
                }
                .width(min: 70, ideal: 90)
                TableColumn("Storage Class", value: \Row.sortClass) { row in
                    Text(row.storageClass ?? "")
                        .foregroundStyle(.secondary)
                }
                .width(min: 90, ideal: 120)
                .defaultVisibility(showClass ? .visible : .hidden)
                TableColumn("Encryption") { row in
                    if row.isFolder {
                        Text("—").foregroundStyle(.tertiary)
                    } else {
                        EncryptionChip(
                            encryption: row.encryption, keys: model.keys,
                            failed: browser.encryptionFailed.contains(row.id),
                            selected: model.selection.contains(row.id))
                    }
                }
                .width(min: 110, ideal: 170)
                .defaultVisibility(showEncryption ? .visible : .hidden)
            } rows: {
                ForEach(browser.rows) { row in
                    if row.isFolder, let loc = browser.location {
                        TableRow(row)
                            .draggable(dragToken(row.id))
                            .dropDestination(for: String.self) { tokens in
                                dropOnFolder(tokens, loc.child(row.id))
                            }
                    } else {
                        TableRow(row)
                            .draggable(dragToken(row.id))
                    }
                }
            }
            .contextMenu(forSelectionType: String.self) { ids in
                if ids.count == 1, let id = ids.first, browser.row(id)?.isFolder == true {
                    Button("Open") { model.activate(ids) }
                }
                if !ids.isEmpty {
                    Button("Copy To…") {
                        model.selection = ids
                        model.copyDestination = model.selectionSource
                    }
                    .disabled(!model.canCopy && model.connections.items.count < 2)
                    Divider()
                    Button("Download…") {
                        model.selection = ids
                        Task { await model.downloadSelection() }
                    }
                    .disabled(!model.canDownload)
                }
                Button("Upload Here…") { Task { await model.chooseAndUpload() } }
                    .disabled(model.writesRefused != nil)
                Button("New Folder…") { model.newFolder() }
                    .disabled(model.writesRefused != nil)
                if let loc = browser.location, loc.bucket != nil {
                    Button("Check Whole Folder…") { model.encryptionScan = loc }
                }
                Button("Export File List…") { model.exportList(browser.location) }
                    .disabled(browser.location == nil)
                if !ids.isEmpty {
                    Divider()
                    Button("Delete…", role: .destructive) {
                        model.selection = ids
                        model.deleteSelection()
                    }
                }
                if !ids.isEmpty {
                    Button(ids.count == 1 ? "Copy Key" : "Copy Keys") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(ids.sorted().joined(separator: "\n"), forType: .string)
                    }
                }
            } primaryAction: { ids in
                model.activate(ids)
            }
            .onCopyCommand { copyCommand(cut: false) }
            .onCutCommand { copyCommand(cut: true) }
            .onPasteCommand(of: [.plainText]) { _ in
                guard model.canPaste else { return }
                Task { await model.paste() }
            }
            .dropDestination(for: URL.self) { urls, _ in
                let files = urls.filter(\.isFileURL)
                guard model.writesRefused == nil, !files.isEmpty else { return false }
                Task { await model.upload(files) }
                return true
            } isTargeted: {
                dropTargeted = $0
            }
            .overlay {
                if dropTargeted {
                    DropHint(refused: model.writesRefused)
                }
            }
            .opacity(browser.stale ? 0.45 : 1)
            .disabled(browser.stale)
            .onChange(of: sortOrder) {
                guard let first = sortOrder.first else { return }
                browser.setSort(.init(key: sortKey(first), ascending: first.order == .forward))
            }
            .onChange(of: browser.sort) {
                // The browser goes back to by name while the listing is incomplete.
                if sortOrder.first.map({ sortKey($0) }) != browser.sort.key
                    || (sortOrder.first?.order == .forward) != browser.sort.ascending
                {
                    sortOrder = [comparator(browser.sort)]
                }
            }
            .onChange(of: browser.rows) {
                guard !browser.stale, let focus = browser.focusKey, browser.row(focus) != nil,
                    model.selection.isEmpty
                else { return }
                model.selection = [focus]
                proxy.scrollTo(focus, anchor: .center)
            }
            .overlay {
                overlay
            }
        }
        .safeAreaInset(edge: .top, spacing: 0) {
            if !browser.keyList.isEmpty {
                KeyListBanner()
                    .padding(8)
            }
        }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            FooterView()
        }
    }

    @ViewBuilder
    private var overlay: some View {
        let browser = model.browser
        if let e = browser.error, browser.rows.isEmpty {
            ContentUnavailableView {
                Label("Cannot List This Folder", systemImage: "exclamationmark.triangle")
            } description: {
                Text(BackendTexts.errorText(e))
            } actions: {
                Button("Try Again") { model.refresh() }
            }
        } else if browser.rows.isEmpty && browser.loading && !browser.stale {
            ProgressView()
        } else if browser.rows.isEmpty && !browser.loading {
            let filtered = !browser.search.isEmpty || !browser.keyList.isEmpty
            ContentUnavailableView(
                filtered ? "No Matches" : "Empty Folder",
                systemImage: filtered ? "magnifyingglass" : "folder.badge.plus")
        }
    }

    private func comparator(_ s: ObjectBrowser.Sort) -> KeyPathComparator<Row> {
        let order: SortOrder = s.ascending ? .forward : .reverse
        return switch s.key {
        case .name: KeyPathComparator(\Row.name, order: order)
        case .modified: KeyPathComparator(\Row.sortModified, order: order)
        case .size: KeyPathComparator(\Row.sortSize, order: order)
        case .storageClass: KeyPathComparator(\Row.sortClass, order: order)
        }
    }

    /// The rows dragged: the selection when the row is in it, else the row.
    private func dragToken(_ id: String) -> String {
        let ids = model.selection.contains(id) ? Array(model.selection) : [id]
        return model.dragToken(for: ids) ?? ""
    }

    private func dropOnFolder(_ tokens: [String], _ dest: Location) {
        guard let token = tokens.first else { return }
        let copyOnly = NSEvent.modifierFlags.contains(.option)
        Task { _ = await model.drop(token, on: dest, copyOnly: copyOnly) }
    }

    /// Edit › Copy/Cut: the selection into the app's clipboard, and its keys as
    /// text into the system's.
    private func copyCommand(cut: Bool) -> [NSItemProvider] {
        guard let src = model.selectionSource else { return [] }
        model.copySelection(cut: cut)
        return [NSItemProvider(object: (src.keys + src.prefixes).sorted().joined(separator: "\n") as NSString)]
    }

    private func sortKey(_ c: KeyPathComparator<Row>) -> ObjectBrowser.SortKey {
        switch c.keyPath {
        case \Row.sortModified: .modified
        case \Row.sortSize: .size
        case \Row.sortClass: .storageClass
        default: .name
        }
    }
}

private struct FooterView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let browser = model.browser
        HStack(spacing: 12) {
            breadcrumbs
            Spacer(minLength: 8)
            if browser.loading {
                ProgressView()
                    .controlSize(.small)
            }
            if browser.location?.bucket != nil, browser.objectCount > 0 {
                Text(String(localized: "Encryption checked for \(browser.encryptionKnown) of \(browser.objectCount)"))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                    .help("“Not checked” is not “not encrypted”: Octobucket asks the storage only about objects you have seen.")
            }
            if let e = browser.error, !browser.rows.isEmpty {
                Label(BackendTexts.errorText(e), systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.orange)
                    .lineLimit(1)
                    .help(BackendTexts.errorText(e))
            }
            Text(summary)
                .foregroundStyle(.secondary)
                .monospacedDigit()
                .lineLimit(1)
        }
        .statusBar()
    }

    private var breadcrumbs: some View {
        let crumbs = model.breadcrumbs
        return HStack(spacing: 5) {
            ForEach(Array(crumbs.enumerated()), id: \.offset) { i, crumb in
                if i > 0 {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 8, weight: .bold))
                        .foregroundStyle(.tertiary)
                }
                if i == crumbs.count - 1 {
                    Text(crumb.name)
                        .fontWeight(.semibold)
                        .lineLimit(1)
                } else {
                    Button(crumb.name) { model.open(crumb.location) }
                        .buttonStyle(.plain)
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .disabled(crumb.location.bucket == nil && model.profile?.addressing == .buckets)
                }
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityLabel("Path")
    }

    private var summary: String {
        let b = model.browser
        let size = b.loadedBytes.formatted(.byteCount(style: .file))
        let counts = String(
            AttributedString(
                localized:
                    "^[\(b.folderCount) folder](inflect: true), ^[\(b.objectCount) object](inflect: true)"
            ).characters)
        // Until the listing is complete, the numbers are of what was loaded.
        return b.complete ? "\(counts) · \(size)" : String(localized: "\(counts) · \(size) so far")
    }
}

/// What a drop from the Finder would do: upload here, or why it cannot.
private struct DropHint: View {
    let refused: String?

    var body: some View {
        RoundedRectangle(cornerRadius: 10)
            .strokeBorder(refused == nil ? AnyShapeStyle(.tint) : AnyShapeStyle(.red), lineWidth: 3)
            .background(
                refused == nil ? AnyShapeStyle(.tint.opacity(0.06)) : AnyShapeStyle(Color.red.opacity(0.05)),
                in: .rect(cornerRadius: 10)
            )
            .overlay(alignment: .bottom) {
                Label(
                    refused.map { $0.isEmpty ? String(localized: "Uploads are not possible here") : $0 }
                        ?? String(localized: "Upload here"),
                    systemImage: refused == nil ? "square.and.arrow.up" : "nosign"
                )
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(.regularMaterial, in: Capsule())
                .padding(16)
            }
            .padding(4)
            .allowsHitTesting(false)
    }
}

/// The listing is that of a key list: what it found nothing for, and the way
/// back to the folder.
private struct KeyListBanner: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        let missing = model.browser.missing
        Banner(missing.isEmpty ? .info : .warning) {
            if missing.isEmpty {
                Text("Showing the objects of a list. Select them to download them.")
            } else {
                Text(
                    "Showing the objects of a list. Nothing was found for \(missing.count) lines: \(Self.sample(missing))."
                )
            }
            HStack {
                Button("Edit List…") { model.findByList() }
                if !missing.isEmpty {
                    Button("Copy Not Found") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(missing.joined(separator: "\n"), forType: .string)
                    }
                }
                Button("Back to Folder") { model.browser.setKeyList("") }
            }
        }
    }

    private static func sample(_ keys: [String]) -> String {
        keys.prefix(5).joined(separator: ", ") + (keys.count > 5 ? ", …" : "")
    }
}
