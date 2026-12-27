import OctoKit
import OctoRPC
import SwiftUI

struct SidebarView: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        @Bindable var model = model
        let connections = model.connections
        List(selection: $model.sidebarSelection) {
            Section("Connections") {
                ForEach(connections.items) { c in
                    ConnectionRow(model: model, connection: c)
                }
            }
            Section("Octobucket") {
                Button {
                    openWindow(id: "jobs")
                } label: {
                    HStack {
                        Label("Jobs", systemImage: "arrow.triangle.2.circlepath")
                        Spacer()
                        if model.jobs.activeCount > 0 {
                            CounterPill(model.jobs.activeCount)
                        }
                    }
                }
                .buttonStyle(.plain)
                .selectionDisabled()
                SettingsLink {
                    Label("SSE-C Keys", systemImage: "key")
                }
                .buttonStyle(.plain)
                .selectionDisabled()
            }
        }
        .listStyle(.sidebar)
        .contextMenu(forSelectionType: SidebarItem.self) { items in
            if items.count == 1, case .bucket(let c, let name)? = items.first {
                Button("Bucket Settings…") { model.bucketSettings = .init(connectionId: c, bucket: name) }
                VersioningItems(model: model, ref: .init(connectionId: c, bucket: name))
                Button("Export File List…") { model.exportList(Location(connectionId: c, bucket: name)) }
                Divider()
                Button("Delete Bucket…", role: .destructive) {
                    model.operationSheet = .deleteBucket(connectionId: c, name: name)
                }
                Divider()
            }
            if let id = connectionId(items), let c = connections.connection(id) {
                if model.hasBuckets(id) {
                    Button("New Bucket…") { model.operationSheet = .newBucket(connectionId: id) }
                }
                Button("Edit Connection…") { model.connectionEditor = .edit(id) }
                Divider()
                Button("Delete Connection…", role: .destructive) { Task { await model.requestDelete(c) } }
            }
        }
        .overlay {
            if connections.loaded && connections.items.isEmpty {
                ContentUnavailableView {
                    Label("No Connections", systemImage: "externaldrive.badge.plus")
                } description: {
                    Text("Add a connection to an S3 storage, an FTP or an SFTP server.")
                } actions: {
                    Button("Add Connection…") { model.connectionEditor = .new }
                }
            }
        }
        .safeAreaInset(edge: .bottom, spacing: 0) {
            VStack(alignment: .leading, spacing: 6) {
                if let e = connections.error {
                    Text(BackendTexts.errorText(e))
                        .noteText()
                }
                Button {
                    model.connectionEditor = .new
                } label: {
                    Label("Add Connection", systemImage: "plus")
                }
                .buttonStyle(.borderless)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(10)
        }
    }
}

/// The connection of a sidebar selection (a bucket's, or itself).
private func connectionId(_ items: Set<SidebarItem>) -> String? {
    guard items.count == 1, let item = items.first else { return nil }
    switch item {
    case .bucket(let c, _): return c
    case .connection(let c): return c
    }
}

private struct ConnectionRow: View {
    /// Passed in: table cells and list rows are hosted apart from the window's environment.
    let model: AppModel
    let connection: Connection

    var body: some View {
        let connections = model.connections
        switch connections.profiles[connection.id] {
        case .loaded(let profile) where profile.addressing == .buckets:
            DisclosureGroup(isExpanded: expanded) {
                BucketRows(model: model, connectionId: connection.id)
            } label: {
                label(profile)
            }
        case .loaded(let profile) where profile.addressing == .paths:
            label(profile)
                .tag(SidebarItem.connection(connection.id))
        case .loaded(let profile):
            // Nothing to browse: the reason of `buckets` says why.
            label(profile)
                .foregroundStyle(.secondary)
                .help(BackendTexts.reason(profile.feature("buckets")?.reason) ?? "")
                .selectionDisabled()
        case .failed(let e):
            Label(connection.name, systemImage: "exclamationmark.triangle")
                .foregroundStyle(.secondary)
                .help(BackendTexts.errorText(e))
                .selectionDisabled()
        case .loading, nil:
            Label(connection.name, systemImage: "cloud")
                .selectionDisabled()
        }
    }

    private func label(_ profile: Profile) -> some View {
        Label {
            HStack(spacing: 6) {
                Text(connection.name)
                    .fontWeight(.medium)
                    .lineLimit(1)
                Spacer(minLength: 4)
                Text(BackendTexts.providerText(profile.provider.name))
                    .noteText()
                    .lineLimit(1)
            }
        } icon: {
            Image(systemName: "cloud")
        }
    }

    private var expanded: Binding<Bool> {
        Binding {
            model.expanded.contains(connection.id)
        } set: { open in
            if open {
                model.expanded.insert(connection.id)
            } else {
                model.expanded.remove(connection.id)
            }
        }
    }
}

private struct BucketRows: View {
    let model: AppModel
    let connectionId: String

    var body: some View {
        let connections = model.connections
        Group {
            switch connections.buckets[connectionId] {
            case .loaded(let buckets):
                if buckets.isEmpty {
                    Text("No buckets")
                        .foregroundStyle(.secondary)
                        .selectionDisabled()
                }
                ForEach(buckets, id: \.name) { b in
                    BucketRow(model: model, connectionId: connectionId, name: b.name)
                        .tag(SidebarItem.bucket(connectionId: connectionId, name: b.name))
                }
            case .failed(let e):
                Label(BackendTexts.errorText(e), systemImage: "exclamationmark.triangle")
                    .foregroundStyle(.secondary)
                    .lineLimit(3)
                    .selectionDisabled()
            case .loading, nil:
                ProgressView()
                    .controlSize(.small)
                    .selectionDisabled()
            }
        }
        .task(id: model.backend.readyCount) {
            if connections.buckets[connectionId] == nil {
                await connections.loadBuckets(connectionId)
            }
        }
    }
}

private struct BucketRow: View {
    let model: AppModel
    let connectionId: String
    let name: String

    var body: some View {
        let key = Connections.BucketKey(connectionId: connectionId, bucket: name)
        let info = model.connections.bucketInfo[key]?.value
        let selected = model.sidebarSelection == .bucket(connectionId: connectionId, name: name)
        Label {
            HStack {
                Text(name)
                    .lineLimit(1)
                Spacer(minLength: 4)
                if info?.versioning == "Enabled" {
                    Image(systemName: "clock.arrow.circlepath")
                        .foregroundStyle(.secondary)
                        .help("Versioning is on")
                        .accessibilityLabel("Versioning is on")
                }
            }
        } icon: {
            BucketIcon(size: 15)
                .foregroundStyle(selected ? AnyShapeStyle(.tint) : AnyShapeStyle(.secondary))
        }
        .task {
            await model.connections.loadBucket(key)
        }
        .dropDestination(for: String.self) { tokens, _ in
            guard let token = tokens.first else { return false }
            let copyOnly = NSEvent.modifierFlags.contains(.option)
            Task { _ = await model.drop(token, on: Location(connectionId: connectionId, bucket: name), copyOnly: copyOnly) }
            return true
        }
    }
}

/// Enable / Suspend Versioning, as the bucket's settings and profile allow.
private struct VersioningItems: View {
    /// Passed in: menu items are hosted apart from the window's environment.
    let model: AppModel
    let ref: AppModel.BucketRef

    var body: some View {
        let key = Connections.BucketKey(connectionId: ref.connectionId, bucket: ref.bucket)
        let info = model.connections.bucketInfo[key]?.value
        let profile = model.connections.profile(for: Location(connectionId: ref.connectionId, bucket: ref.bucket))
        // Unknown versioning (unreadable) offers nothing rather than "Enable".
        if let info, !(info.unreadable ?? []).contains("versioning"), profile?.offers("versioning") ?? true {
            if info.versioning == "Enabled" {
                if profile?.feature("versioning")?.params?["canSuspend"]?.bool != false {
                    Button("Suspend Versioning") { Task { await model.setVersioning(ref, enabled: false) } }
                }
            } else {
                Button("Enable Versioning") { Task { await model.setVersioning(ref, enabled: true) } }
            }
        }
    }
}
