import OctoKit
import OctoRPC
import SwiftUI

struct MainView: View {
    @Environment(AppModel.self) private var model
    @State private var search = ""

    var body: some View {
        @Bindable var model = model
        NavigationSplitView {
            SidebarView()
                .navigationSplitViewColumnWidth(min: 200, ideal: 240, max: 360)
        } detail: {
            Group {
                if model.browser.location != nil {
                    switch model.mode {
                    case .objects: BrowserView()
                    case .versions: VersionsView()
                    case .deleted: DeletedView()
                    }
                } else {
                    ContentUnavailableView {
                        Label {
                            Text("No Bucket Selected")
                        } icon: {
                            BucketIcon(size: 44)
                        }
                    } description: {
                        Text("Choose a bucket or a connection in the sidebar.")
                    }
                }
            }
            .inspector(isPresented: $model.showInspector) {
                InspectorView()
                    .inspectorColumnWidth(min: 240, ideal: 300, max: 420)
            }
        }
        .navigationTitle(title)
        .navigationSubtitle(subtitle)
        .toolbar { toolbar }
        .searchable(text: $search, placement: .toolbar, prompt: Text("Prefix"))
        .task(id: search) {
            // Searching lists on the server: wait for typing to pause.
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled else { return }
            model.browser.setSearch(search)
        }
        .onChange(of: model.browser.location) {
            if model.browser.search.isEmpty {
                search = ""
            }
        }
        .modifier(MainSheets())
        .modifier(ReloadAfterWrites())
        .overlay(alignment: .top) {
            if model.backend.state == .crashed || model.backend.state == .starting {
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text("Restarting the backend…")
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
                .background(.regularMaterial, in: Capsule())
                .padding(.top, 8)
            }
        }
    }

    @ToolbarContentBuilder
    private var toolbar: some ToolbarContent {
        ToolbarItemGroup(placement: .navigation) {
            Button {
                model.goBack()
            } label: {
                Label("Back", systemImage: "chevron.left")
            }
            .disabled(!model.canGoBack)
            .help("Back")
            Button {
                model.goForward()
            } label: {
                Label("Forward", systemImage: "chevron.right")
            }
            .disabled(!model.canGoForward)
            .help("Forward")
        }
        ToolbarItem(placement: .primaryAction) {
            if model.offersVersions {
                @Bindable var model = model
                Picker("View", selection: $model.mode) {
                    Text("Objects").tag(BrowseMode.objects)
                    Text("Versions").tag(BrowseMode.versions)
                    Text("Deleted").tag(BrowseMode.deleted)
                }
                .pickerStyle(.segmented)
                .help("What to show of the bucket")
            }
        }
        ToolbarItemGroup(placement: .primaryAction) {
            Button {
                Task { await model.chooseAndUpload() }
            } label: {
                Label("Upload", systemImage: "square.and.arrow.up")
            }
            .disabled(model.writesRefused != nil)
            .help(model.writesRefused.map { $0.isEmpty ? String(localized: "Upload") : $0 } ?? String(localized: "Upload"))
            Button {
                Task { await model.downloadSelection() }
            } label: {
                Label("Download", systemImage: "square.and.arrow.down")
            }
            .disabled(model.selection.isEmpty || !model.canDownload)
            .help("Download")
            Button {
                model.newFolder()
            } label: {
                Label("New Folder", systemImage: "folder.badge.plus")
            }
            .disabled(model.writesRefused != nil)
            .help("New Folder")
        }
        ToolbarItemGroup(placement: .primaryAction) {
            Button {
                model.findByList()
            } label: {
                Label("Find by List", systemImage: "text.magnifyingglass")
            }
            .disabled(model.browser.location == nil || model.mode != .objects)
            .help("Find by List")
            Button {
                model.exportList(model.browser.location)
            } label: {
                Label("Export File List", systemImage: "list.bullet.rectangle")
            }
            .disabled(model.browser.location == nil)
            .help("Save the list of all files in this folder and its subfolders as CSV")
            TransfersButton(model: model)
            Button {
                model.refresh()
            } label: {
                Label("Refresh", systemImage: "arrow.clockwise")
            }
            .disabled(model.browser.location == nil)
            .help("Refresh")
            Button {
                model.showInspector.toggle()
            } label: {
                Label("Inspector", systemImage: "sidebar.trailing")
            }
            .help(model.showInspector ? "Hide Inspector" : "Show Inspector")
        }
    }

    private var title: String {
        // Locked, the title shows nothing of the storage (the Window menu, Mission Control).
        guard !model.lock.locked, let loc = model.browser.location else { return "Octobucket" }
        return loc.bucket ?? model.connection?.name ?? "Octobucket"
    }

    private var subtitle: String {
        guard !model.lock.locked, let loc = model.browser.location else { return "" }
        var parts: [String] = []
        if loc.bucket != nil, let c = model.connection {
            parts.append(c.name)
        }
        if !loc.prefix.isEmpty {
            parts.append(loc.prefix)
        }
        if let b = loc.bucket,
            let info = model.connections.bucketInfo[.init(connectionId: loc.connectionId, bucket: b)]?.value,
            info.versioning == "Enabled"
        {
            parts.append(String(localized: "Versioning"))
        }
        return parts.joined(separator: " · ")
    }
}

/// The sheets and alerts of the main window. A modifier of its own: in one
/// chain with the window they made its body slow to type-check.
private struct MainSheets: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        @Bindable var model = model
        content
            .sheet(item: $model.connectionEditor) { editor in
                ConnectionSheet(form: ConnectionForm(api: model.api, connectionId: editor.connectionId))
                    .environment(model)
            }
            .sheet(item: $model.operationSheet) { sheet in
                OperationSheetView(sheet: sheet)
                    .environment(model)
            }
            .sheet(item: $model.conflict) { r in
                ConflictSheet(request: r)
            }
            .sheet(item: $model.bucketSettings) { ref in
                BucketSettingsSheet(connectionId: ref.connectionId, bucket: ref.bucket)
                    .environment(model)
            }
            .sheet(item: $model.encryptionScan) { loc in
                EncryptionScanSheet(location: loc)
                    .environment(model)
            }
            .sheet(item: $model.copyDestination) { src in
                CopyDestinationSheet(source: src)
                    .environment(model)
            }
            .modifier(MainAlerts())
    }
}

private struct MainAlerts: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        content
            .alert(deleteTitle, isPresented: deleting, presenting: model.pendingDelete) { pending in
                Button("Delete", role: .destructive) { Task { await model.delete(pending.connection) } }
                Button("Cancel", role: .cancel) {}
                    .keyboardShortcut(.defaultAction)
            } message: { pending in
                Text(deleteMessage(pending))
            }
            .alert(model.notice?.title ?? "", isPresented: noticing, presenting: model.notice) { _ in
                Button("OK") {}
            } message: { n in
                Text(n.message)
            }
            .alert("Something Went Wrong", isPresented: alerting, presenting: model.alertError) { _ in
                Button("OK") {}
            } message: { e in
                Text(BackendTexts.errorText(e))
            }
    }

    private var deleting: Binding<Bool> {
        Binding {
            model.pendingDelete != nil
        } set: {
            if !$0 { model.pendingDelete = nil }
        }
    }

    private var noticing: Binding<Bool> {
        Binding {
            model.notice != nil
        } set: {
            if !$0 { model.notice = nil }
        }
    }

    private var alerting: Binding<Bool> {
        Binding {
            model.alertError != nil
        } set: {
            if !$0 { model.alertError = nil }
        }
    }

    private var deleteTitle: String {
        String(localized: "Delete “\(model.pendingDelete?.connection.name ?? "")”?")
    }

    private func deleteMessage(_ p: AppModel.PendingDelete) -> String {
        var text = String(
            localized:
                "The connection's settings and its access keys are removed from this Mac. Nothing is deleted in the storage.")
        if let k = p.keyed, k.objects > 0 {
            let names = (k.keys ?? []).map(\.name).joined(separator: ", ")
            text +=
                "\n\n"
                + String(
                    AttributedString(
                        localized:
                            "Octobucket knows ^[\(k.objects) object](inflect: true) of it encrypted with saved keys (\(names)). The keys stay; keep them to read those objects."
                    ).characters)
        }
        return text
    }

}

/// Lists the folder shown again once an upload or a copy into it ended.
private struct ReloadAfterWrites: ViewModifier {
    @Environment(AppModel.self) private var model
    @State private var changed = 0

    func body(content: Content) -> some View {
        content
            .onChange(of: model.transfers.finishedUploads) {
                // An upload into the folder shown, or below it.
                if touches(model.transfers.finishedUploads.keys, below: true) {
                    changed += 1
                }
            }
            .onChange(of: model.copies.finished) {
                if touches(model.copies.finished.keys, below: false) {
                    changed += 1
                }
            }
            .task(id: changed) {
                guard changed > 0 else { return }
                try? await Task.sleep(for: .milliseconds(400))
                guard !Task.isCancelled else { return }
                model.browser.reload()
            }
    }

    private func touches(_ places: some Sequence<Location>, below: Bool) -> Bool {
        guard let loc = model.browser.location else { return false }
        return places.contains {
            $0.connectionId == loc.connectionId && $0.bucket == loc.bucket && (!below || $0.prefix.hasPrefix(loc.prefix))
        }
    }
}
