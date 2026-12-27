// SPDX-License-Identifier: Apache-2.0
// Layout A: connections/buckets sidebar · object table · properties panel,
// transfer status in the footer.
import QtCore
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Dialogs
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

Kirigami.Page {
    id: page

    property string connectionId: ""
    property string connectionName: ""
    property string connectionSummary: ""
    property string bucket: ""
    // "Enabled" | "Suspended" | "" (never enabled)
    property string bucketVersioning: ""
    readonly property bool bucketVersioned: bucketVersioning === "Enabled"
    // Suspended buckets still have versions worth browsing.
    readonly property bool hasVersions: bucketVersioning !== ""
    // "objects" | "versions" | "deleted"
    property string mode: "objects"
    // Key whose history the right panel shows in the versions/deleted modes.
    property string historyKey: ""
    property bool bucketObjectLock: false
    // The day lifecycle rules started emptying the bucket and the day it
    // should be empty by, as bucket.info reports them ("" = not emptying).
    property string bucketEmptySince: ""
    property string bucketEmptyExpected: ""
    // Why bucket.info says writes into the bucket are refused ({reason,
    // params}, null = they are not): Upload, New Folder, Paste, drops and
    // restoring versions are not offered then.
    property var bucketWritesRefused: null
    readonly property string writesRefused: bucketWritesRefused
        ? BackendTexts.detail(bucketWritesRefused.reason, bucketWritesRefused.params) : ""
    // The settings bucket.info could not read (unknown, not off).
    property var bucketUnreadable: []
    readonly property var profile: Profiles.get(connectionId, bucket)
    readonly property bool versioningSupported: Profiles.available(profile, "versioning")
    readonly property bool sseCSupported: Profiles.available(profile, "sseC")
    readonly property bool serverCopy: Profiles.available(profile, "serverCopy")
    // Moving within the storage; when it is not offered, why ("" when it is).
    readonly property bool canMove: Profiles.available(profile, "move")
    readonly property string moveReason: {
        const f = Profiles.feature(profile, "move")
        return canMove || !f ? "" : BackendTexts.reason(f.reason)
    }
    readonly property string unreadableNote: {
        const v = bucketUnreadable.includes("versioning"), l = bucketUnreadable.includes("objectLock")
        if (v && l)
            return i18n("The versioning and Object Lock settings of this bucket could not be read (no permission or a server error), so version history and retention are not shown. Old versions and locks may still exist.")
        if (v)
            return i18n("The versioning setting of this bucket could not be read (no permission or a server error), so version history is not shown. Old versions may still exist.")
        if (l)
            return i18n("The Object Lock setting of this bucket could not be read (no permission or a server error), so retention is not shown. Objects may still be locked.")
        return ""
    }
    // Why the clipboard cannot be pasted here (a copy.check reason), "" if it can.
    property string pasteReason: ""
    property var pasteParams: null
    // Copies no dialog shows (the dialog let go of them, or copy.list found
    // them running) as last reported; interrupted: the backend stopped
    // while they ran.
    property var backgroundCopies: []

    // The connection has no buckets (its profile says so): the browser shows
    // its folders from the root, and nothing of buckets applies.
    readonly property bool bucketless: Profiles.addressing(connectionProfile) === "paths"
    // The provider's matrix: what objects of this connection can carry.
    readonly property var connectionProfile: Profiles.get(connectionId, "")
    readonly property bool storageClasses: Profiles.available(connectionProfile, "storageClasses")
    // Encryption with customer keys: what the encryption column and checks
    // are about (they also show SSE-S3 and SSE-KMS). The matrix rather than
    // the bucket's probe: a bucket refusing customer keys still has
    // encrypted objects to show.
    readonly property bool encryption: Profiles.available(connectionProfile, "sseC")
    // There is a place to browse: a bucket, or a connection without buckets.
    readonly property bool hasLocation: connectionId !== "" && (bucket !== "" || bucketless)
    // Saved encryption keys (id → name) and the key new uploads to this
    // bucket are encrypted with ("" = none).
    property var keyNames: ({})
    property var keyList: []
    property string bucketKeyId: ""
    // The bucket's key as last seen: when it changes, remembered answers
    // such as "key needed" are worth asking for again.
    property string bucketKeySeen: ""
    readonly property int selectedCount: objects.selectedCount

    // Folders of this bucket left by navigation, for Back/Forward (toolbar,
    // Alt+Left/Right, mouse side buttons).
    property var backStack: []
    property var forwardStack: []
    property string shownPrefix: ""
    property bool travelling: false

    title: !hasLocation ? i18nc("@title", "Storage") : bucket !== "" ? bucket : connectionName
    padding: 0
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None

    function openBucket(connId, connName, summary, bucketName, versioning) {
        connectionId = connId
        connectionName = connName
        connectionSummary = summary
        bucket = bucketName
        bucketVersioning = versioning || ""
        mode = "objects"
        historyKey = ""
        bucketObjectLock = false
        bucketEmptySince = ""
        bucketEmptyExpected = ""
        bucketWritesRefused = null
        bucketUnreadable = []
        loadBucketInfo()
        objects.connectionId = connId
        objects.bucket = bucketName
        objects.prefix = ""
        searchField.text = ""
        resetHistory()
        loadKeys()
    }

    function loadBucketInfo() {
        const connId = connectionId, bucketName = bucket
        if (bucketName === "")
            return
        Api.bucketInfo({ connectionId: connId, bucket: bucketName }, (r, err) => {
            if (err || connectionId !== connId || bucket !== bucketName)
                return
            bucketObjectLock = r.objectLock
            bucketVersioning = r.versioning
            bucketEmptySince = r.emptySince || ""
            bucketEmptyExpected = r.emptyExpected || ""
            bucketWritesRefused = r.writesRefused || null
            bucketUnreadable = r.unreadable || []
        })
    }

    function stopEmptying() {
        const connId = connectionId, bucketName = bucket
        Api.bucketCancelEmpty({ connectionId: connId, bucket: bucketName }, (r, err) => {
            if (err) {
                showError(BackendTexts.errorText(err))
                return
            }
            sidebar.refreshBuckets(connId)
            if (connectionId === connId && bucket === bucketName)
                loadBucketInfo()
        })
    }

    function resetHistory() {
        backStack = []
        forwardStack = []
        shownPrefix = objects.prefix
    }

    // A search changes the location too, but not the folder.
    function recordLocation() {
        const p = objects.prefix
        if (p === shownPrefix)
            return
        if (!travelling) {
            backStack = backStack.concat([shownPrefix])
            forwardStack = []
        }
        shownPrefix = p
    }

    function travel(prefix) {
        travelling = true
        objects.prefix = prefix
        travelling = false
    }

    function goBack() {
        if (backStack.length === 0)
            return
        const p = backStack[backStack.length - 1]
        backStack = backStack.slice(0, -1)
        forwardStack = forwardStack.concat([shownPrefix])
        travel(p)
    }

    function goForward() {
        if (forwardStack.length === 0)
            return
        const p = forwardStack[forwardStack.length - 1]
        forwardStack = forwardStack.slice(0, -1)
        backStack = backStack.concat([shownPrefix])
        travel(p)
    }

    // Names of the saved keys and the key in effect for the bucket.
    function loadKeys() {
        const connId = connectionId, bucketName = bucket
        Api.keyList({}, (r, err) => {
            if (err)
                return
            const names = {}
            for (const k of r.items)
                names[k.id] = k.name
            keyNames = names
            keyList = r.items
        })
        if (!hasLocation || bucketName === "")
            return
        Api.keyDefaults({ connectionId: connId }, (r, err) => {
            if (err || connId !== connectionId || bucketName !== bucket)
                return
            const own = r.items.find(d => (d.bucket || "") === bucketName)
            const d = own || r.items.find(d => !d.bucket) || {}
            bucketKeyId = d.keyId || ""
            const seen = connId + "/" + bucketName + ":" + bucketKeyId
            const changed = bucketKeySeen !== "" && bucketKeySeen !== seen && bucketKeySeen.startsWith(connId + "/" + bucketName + ":")
            bucketKeySeen = seen
            if (changed)
                objects.reload()
        })
    }

    function closeConnection(connId) {
        if (connectionId === connId) {
            connectionId = ""
            bucket = ""
            objects.connectionId = ""
            resetHistory()
        }
    }

    // The bucket's connection stays open in the sidebar.
    function closeBucket() {
        bucket = ""
        bucketVersioning = ""
        bucketEmptySince = ""
        bucketEmptyExpected = ""
        bucketWritesRefused = null
        bucketUnreadable = []
        mode = "objects"
        historyKey = ""
        objects.bucket = ""
        resetHistory()
    }

    // Reload every view after a change that affects several of them.
    function refreshAll() {
        objects.reload()
        if (mode === "versions")
            versionsModel.reload()
        if (mode === "deleted")
            deletedModel.reload()
        deletedCounter.reload()
    }

    function showHistory(key) {
        historyKey = key
        mode = "versions"
    }

    // A server whose identity the connection does not trust: the code's text
    // says to review it in the connection's settings (other errors keep the
    // backend's message here).
    function untrustedText(kind, detail) {
        return kind === "untrusted" ? BackendTexts.detail(detail) : ""
    }

    // What was asked for and did not start, each with why ([{what, text}]),
    // until the banner is closed: one request may refuse several of its items.
    property var notStarted: []
    readonly property int notStartedShown: 100

    function showError(text) {
        notStarted = []
        errorBanner.text = text
        errorBanner.visible = true
    }

    function noteNotStarted(what, text) {
        const list = errorBanner.visible ? notStarted.slice() : []
        list.push({ what: what, text: text })
        notStarted = list
        errorBanner.text = list.length === 1 ? i18n("%1: %2", what, text)
                                             : i18np("%1 item was not started.", "%1 items were not started.", list.length)
        errorBanner.visible = true
    }

    // Asks where to save the list of the objects of the current folder; the
    // suggested name is the bucket (the connection, without buckets) and the
    // folder.
    function exportList() {
        const parts = [page.bucket !== "" ? page.bucket : page.connectionName]
        const folder = objects.prefix.replace(/\/$/, "")
        if (folder !== "")
            parts.push(folder.split("/").pop())
        const name = parts.join("-").replace(/[\\/:*?"<>|]/g, "_") + ".csv"
        exportSaveDialog.source = { connectionId: page.connectionId, bucket: page.bucket, prefix: objects.prefix }
        exportSaveDialog.selectedFile = exportSaveDialog.currentFolder + "/" + encodeURIComponent(name)
        exportSaveDialog.open()
    }

    function openKeyList() {
        findByListDialog.initialText = objects.keyList
        findByListDialog.open()
    }

    function downloadSelection() {
        const keys = objects.selectedKeys()
        const prefixes = objects.selectedPrefixes()
        if (keys.length === 0 && prefixes.length === 0)
            return
        downloadDialog.source = { connectionId: connectionId, bucket: bucket, keys: keys, prefixes: prefixes,
                                  keyId: properties.chosenKeyId }
        downloadDialog.open()
    }

    function deleteSelection() {
        const keys = objects.selectedKeys()
        const prefixes = objects.selectedPrefixes()
        if (keys.length + prefixes.length === 0)
            return
        deleteDialog.connectionId = connectionId
        deleteDialog.bucket = bucket
        deleteDialog.versioned = bucketVersioned
        deleteDialog.start(keys, prefixes)
    }

    // The selection as copy.* takes it.
    function selectionSource() {
        return { connectionId: connectionId, bucket: bucket, prefix: objects.prefix,
                 keys: objects.selectedKeys(), prefixes: objects.selectedPrefixes() }
    }

    // mode: "copy" | "move"
    function copySelection(mode) {
        const src = selectionSource()
        if (src.keys.length + src.prefixes.length > 0)
            copyDialog.choose(src, mode, bucket, objects.prefix)
    }

    function clipSelection(cut) {
        const src = selectionSource()
        if (src.keys.length + src.prefixes.length > 0)
            ObjectClipboard.put(src, cut)
    }

    // Pastes into the current folder: starts at once if the backend agrees,
    // else the dialog shows why not.
    function paste() {
        if (ObjectClipboard.count === 0 || !hasLocation || mode !== "objects")
            return
        const src = ObjectClipboard.source()
        copyDialog.fromClipboard = true
        copyDialog.confirm(src, ObjectClipboard.cut ? "move" : "copy",
                           { connectionId: connectionId, bucket: bucket, prefix: objects.prefix }, true)
    }

    function checkPaste() {
        const seq = ++pasteTimer.seq
        if (ObjectClipboard.count === 0 || !hasLocation) {
            pasteReason = ""
            pasteParams = null
            return
        }
        const p = ObjectClipboard.source()
        p.destConnectionId = connectionId
        p.destBucket = bucket
        p.destPrefix = objects.prefix
        p.mode = ObjectClipboard.cut ? "move" : "copy"
        Api.copyCheck(p, (r, err) => {
            if (seq === pasteTimer.seq) {
                page.pasteReason = err ? "" : (r.reason || "")
                page.pasteParams = err ? null : (r.params || null)
            }
        })
    }

    // A drop of objects dragged in the table (JSON of a selection).
    function dropObjects(json, destConnId, destBucket, destPrefix, copy) {
        let src
        try {
            src = JSON.parse(json)
        } catch (e) {
            return
        }
        copyDialog.fromClipboard = false
        copyDialog.confirm(src, copy ? "copy" : "move",
                           { connectionId: destConnId, bucket: destBucket, prefix: destPrefix }, false)
    }

    // c: a Copy; replaces the one with its id or adds it.
    function showBackgroundCopy(c) {
        const list = backgroundCopies.filter(o => o.id !== c.id)
        const i = backgroundCopies.findIndex(o => o.id === c.id)
        list.splice(i < 0 ? list.length : i, 0, c)
        backgroundCopies = list
    }

    function closeBackgroundCopy(id) {
        backgroundCopies = backgroundCopies.filter(o => o.id !== id)
    }

    // A copy running that no dialog owns is shown rather than left unseen.
    function findBackgroundCopies() {
        Api.copyList({}, (r, err) => {
            if (err)
                return
            for (const c of r.items) {
                if (c.state === "running" && c.id !== copyDialog.copyId)
                    page.showBackgroundCopy(c)
            }
        })
    }

    Component.onCompleted: {
        if (Backend.ready)
            findBackgroundCopies()
    }

    Connections {
        target: Backend
        function onReady() {
            page.findBackgroundCopies()
        }
        function onStateChanged() {
            if (Backend.ready)
                return
            // A restarted backend numbers its copies anew: the ids shown are
            // no longer theirs.
            page.backgroundCopies = page.backgroundCopies.map(c => c.lost ? c
                : Object.assign({}, c, { id: "lost:" + c.id + ":" + c.started, lost: true, interrupted: c.state === "running" }))
        }
        function onNotificationReceived(method, params) {
            if (method !== "copy" || !page.backgroundCopies.some(c => c.id === params.id))
                return
            page.showBackgroundCopy(params)
            if (params.state !== "running")
                page.refreshAll()
        }
    }

    Timer {
        id: pasteTimer
        property int seq: 0
        interval: 250
        onTriggered: page.checkPaste()
    }
    Connections {
        target: ObjectClipboard
        function onMarkedChanged() { pasteTimer.restart() }
    }
    Connections {
        target: objects
        function onLocationChanged() {
            pasteTimer.restart()
            page.recordLocation()
        }
    }

    // Versions of the current folder ("All Versions" mode).
    S3VersionModel {
        id: versionsModel
        objectName: "versionsModel"
        connectionId: page.mode === "versions" ? page.connectionId : ""
        bucket: page.bucket
        prefix: objects.prefix
    }

    // Deleted objects below the current folder ("Deleted" mode).
    S3DeletedModel {
        id: deletedModel
        objectName: "deletedModel"
        connectionId: page.mode === "deleted" ? page.connectionId : ""
        bucket: page.bucket
        prefix: objects.prefix
    }

    // First page of deleted objects for the "Deleted · N" counter.
    S3DeletedModel {
        id: deletedCounter
        pageSize: 1000
        connectionId: page.hasVersions ? page.connectionId : ""
        bucket: page.bucket
        prefix: objects.prefix
    }

    // Back from another page (bucket settings, keys): the keys may have
    // changed, and the emptying may have been stopped.
    Connections {
        target: applicationWindow().pageStack.layers
        function onDepthChanged() {
            if (applicationWindow().pageStack.layers.depth === 1) {
                page.loadKeys()
                page.loadBucketInfo()
            }
        }
    }

    S3ObjectModel {
        id: objects
        objectName: "objectModel"
        bucketless: page.bucketless
        rootName: page.connectionName
        encryptionChecks: page.encryption
        onErrorChanged: {
            // The sidebar's list then decides: bucketGone if the bucket is not there.
            if (errorDetail === "bucketNotFound")
                sidebar.refreshBuckets(page.connectionId)
            else if (errorString !== "" && errorKind !== "notFound")
                page.showError(page.untrustedText(errorKind, errorDetail) || errorString)
        }
    }

    Connections {
        target: Transfers
        function onRequestFailed(what, message, kind, detail, params) {
            page.noteNotStarted(what, BackendTexts.errorText({ message: message, detail: detail, params: params }))
        }
        function onUploadSkipped(paths, counts, truncated) {
            const parts = Object.keys(counts).map(code => BackendTexts.uploadSkipped(code, counts[code]) || code)
            skippedBanner.text = i18n("Not uploaded: %1.", parts.join(", "))
            skippedBanner.visible = true
            skippedDialog.title = i18nc("@title:dialog", "Not Uploaded")
            skippedDialog.lines = paths.map(p => i18nc("%1 local path, %2 why it was not uploaded", "%1 — %2",
                                                       p.localPath, BackendTexts.uploadSkipReason(p.reason)))
            skippedDialog.truncated = truncated
        }
        function onDownloadSkipped(keys, counts, truncated) {
            const parts = Object.keys(counts).map(code => BackendTexts.downloadSkipped(code, counts[code]) || code)
            skippedBanner.text = i18n("Not downloaded: %1.", parts.join(", "))
            skippedBanner.visible = true
            skippedDialog.title = i18nc("@title:dialog", "Not Downloaded")
            skippedDialog.lines = keys.map(k => i18nc("%1 object key, %2 why it was not downloaded", "%1 — %2",
                                                      k.key, BackendTexts.downloadSkipReason(k.reason)))
            skippedDialog.truncated = truncated
        }
        function onFinished(id, state) {
            // Refresh the listing when an upload into the current folder completes.
            if (state === "done" && page.hasLocation && Transfers.activeCount === 0)
                objects.reload()
        }
    }

    actions: [
        Kirigami.Action {
            id: uploadAction
            text: i18nc("@action:intoolbar", "Upload…")
            icon.name: "cloud-upload"
            enabled: page.hasLocation && page.mode === "objects" && page.writesRefused === ""
            tooltip: page.writesRefused
            shortcut: "Ctrl+U"
            onTriggered: {
                uploadDialog.destination = { connectionId: page.connectionId, bucket: page.bucket, prefix: objects.prefix }
                uploadDialog.open()
            }
        },
        Kirigami.Action {
            id: downloadAction
            text: i18nc("@action:intoolbar", "Download…")
            icon.name: "cloud-download"
            enabled: page.hasLocation && page.mode === "objects" && page.selectedCount > 0
            shortcut: "Ctrl+D"
            onTriggered: page.downloadSelection()
        },
        Kirigami.Action {
            id: newFolderAction
            text: i18nc("@action:intoolbar", "New Folder…")
            icon.name: "folder-new"
            enabled: page.hasLocation && page.mode === "objects" && page.writesRefused === ""
            tooltip: page.writesRefused
            shortcut: "Ctrl+Shift+N"
            onTriggered: newFolderDialog.open()
        },
        Kirigami.Action {
            id: synchronizeAction
            text: i18nc("@action:intoolbar", "Synchronize…")
            icon.name: "folder-sync"
            enabled: page.hasLocation
            visible: Profiles.available(page.profile, "sync")
            tooltip: page.bucket !== "" ? i18n("Sync a local folder with this folder of the bucket")
                                        : i18n("Sync a local folder with this folder of the connection")
            onTriggered: applicationWindow().showSync({
                name: (page.bucket || page.connectionName) + (objects.prefix ? "/" + objects.prefix : ""),
                source: { type: "local", path: "" },
                dest: { type: "connection", connectionId: page.connectionId, bucket: page.bucket, prefix: objects.prefix }
            })
        },
        Kirigami.Action {
            id: copyToAction
            objectName: "copyToAction"
            text: i18nc("@action:intoolbar", "Copy To…")
            icon.name: "edit-copy"
            enabled: page.hasLocation && page.mode === "objects" && page.selectedCount > 0
            visible: page.serverCopy
            displayHint: Kirigami.DisplayHint.AlwaysHide
            onTriggered: page.copySelection("copy")
        },
        Kirigami.Action {
            id: moveToAction
            objectName: "moveToAction"
            text: i18nc("@action:intoolbar", "Move To…")
            icon.name: "edit-move"
            enabled: page.hasLocation && page.mode === "objects" && page.selectedCount > 0 && page.canMove
            visible: page.serverCopy
            tooltip: page.moveReason
            displayHint: Kirigami.DisplayHint.AlwaysHide
            onTriggered: page.copySelection("move")
        },
        Kirigami.Action {
            id: pasteAction
            objectName: "pasteAction"
            text: ObjectClipboard.cut ? i18ncp("@action:intoolbar", "Move %1 Item Here", "Move %1 Items Here", ObjectClipboard.count)
                                      : i18ncp("@action:intoolbar", "Paste %1 Item", "Paste %1 Items", ObjectClipboard.count)
            icon.name: "edit-paste"
            visible: page.serverCopy && ObjectClipboard.count > 0
            enabled: page.hasLocation && page.mode === "objects" && page.pasteReason === ""
                     && page.writesRefused === ""
            tooltip: page.writesRefused !== "" ? page.writesRefused
                     : page.pasteReason !== "" ? BackendTexts.detail(page.pasteReason, page.pasteParams) : ""
            onTriggered: page.paste()
        },
        Kirigami.Action {
            id: deleteAction
            text: i18nc("@action:intoolbar", "Delete…")
            icon.name: "edit-delete"
            enabled: page.hasLocation && page.mode === "objects" && page.selectedCount > 0
            shortcut: StandardKey.Delete
            onTriggered: page.deleteSelection()
        },
        Kirigami.Action {
            id: exportListAction
            objectName: "exportListAction"
            text: i18nc("@action:intoolbar", "Export File List…")
            icon.name: "document-export"
            enabled: page.hasLocation && page.mode === "objects"
            displayHint: Kirigami.DisplayHint.AlwaysHide
            tooltip: i18n("Save the list of all files in this folder and its subfolders as CSV")
            onTriggered: page.exportList()
        },
        Kirigami.Action {
            id: bucketSettingsAction
            text: i18nc("@action:intoolbar", "Bucket Settings…")
            icon.name: "configure"
            enabled: page.hasLocation
            visible: page.bucket !== ""
            displayHint: Kirigami.DisplayHint.AlwaysHide
            onTriggered: applicationWindow().showBucketSettings(page.connectionId, page.bucket)
        },
        Kirigami.Action {
            id: refreshAction
            objectName: "refreshAction"
            text: i18nc("@action:intoolbar", "Refresh")
            icon.name: "view-refresh"
            enabled: page.hasLocation
            shortcut: StandardKey.Refresh
            displayHint: Kirigami.DisplayHint.IconOnly
            tooltip: page.bucketless ? i18n("Read the folder again")
                                     : i18n("Read the folder and the connection's bucket list again")
            onTriggered: {
                page.refreshAll()
                page.loadBucketInfo()
                sidebar.refreshBuckets(page.connectionId)
            }
        }
    ]

    // A toolbar button showing one of the page's actions.
    component ActionButton: QQC2.Button {
        implicitHeight: Tokens.controlHeight
        visible: action ? action.visible : true
        QQC2.ToolTip.text: action && action.tooltip ? action.tooltip : ""
        QQC2.ToolTip.visible: hovered && QQC2.ToolTip.text !== ""
        QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
    }

    component NavButton: QQC2.ToolButton {
        display: QQC2.AbstractButton.IconOnly
        implicitWidth: Tokens.controlHeightSmall
        implicitHeight: Tokens.controlHeightSmall
        QQC2.ToolTip.text: text
        QQC2.ToolTip.visible: hovered
        QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
    }

    header: ColumnLayout {
        spacing: 0

        // App bar: name, prefix search, main menu.
        QQC2.Control {
            objectName: "appBar"
            Layout.fillWidth: true
            Kirigami.Theme.colorSet: Kirigami.Theme.Header
            Kirigami.Theme.inherit: false
            leftPadding: Tokens.spacingLarge
            rightPadding: Tokens.spacingLarge
            topPadding: Tokens.spacing
            bottomPadding: Tokens.spacing + 1

            background: Rectangle {
                color: Kirigami.Theme.backgroundColor
                Rectangle {
                    anchors.left: parent.left
                    anchors.right: parent.right
                    anchors.bottom: parent.bottom
                    height: 1
                    color: Tokens.frameColor(Kirigami.Theme)
                }
            }

            contentItem: RowLayout {
                spacing: Tokens.spacingLarge

                RowLayout {
                    spacing: Tokens.spacing
                    Kirigami.Icon {
                        source: Qt.resolvedUrl("../data/octobucket-micro.svg")
                        isMask: false
                        implicitWidth: Tokens.px(28)
                        implicitHeight: Tokens.px(28)
                    }
                    QQC2.Label {
                        text: i18nc("@title:window", "Octobucket")
                        font: Tokens.cardTitleFont
                    }
                }

                Item {
                    Layout.fillWidth: true
                    implicitHeight: searchField.implicitHeight
                    implicitWidth: Kirigami.Units.gridUnit * 8

                    Kirigami.SearchField {
                        id: searchField
                        objectName: "searchField"
                        anchors.centerIn: parent
                        width: Math.min(parent.width, Tokens.px(420))
                        implicitHeight: Tokens.controlHeight
                        enabled: page.hasLocation && page.mode === "objects"
                        placeholderText: i18n("Search by prefix…")
                        delaySearch: true
                        onAccepted: objects.searchText = text
                    }
                }

                QQC2.ToolButton {
                    objectName: "findByListButton"
                    icon.name: "edit-find"
                    display: QQC2.AbstractButton.IconOnly
                    text: i18nc("@action:button", "Find by List…")
                    enabled: page.hasLocation && page.mode === "objects"
                    implicitWidth: Tokens.controlHeightLarge
                    implicitHeight: Tokens.controlHeightLarge
                    QQC2.ToolTip.text: text
                    QQC2.ToolTip.visible: hovered
                    QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                    onClicked: page.openKeyList()
                }

                QQC2.ToolButton {
                    objectName: "appMenuButton"
                    icon.name: "application-menu"
                    display: QQC2.AbstractButton.IconOnly
                    text: i18nc("@action:button", "Main Menu")
                    implicitWidth: Tokens.controlHeightLarge
                    implicitHeight: Tokens.controlHeightLarge
                    QQC2.ToolTip.text: text
                    QQC2.ToolTip.visible: hovered
                    QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                    onClicked: applicationWindow().showAppMenu(this)
                }
            }
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            visible: (Backend.stateName === "crashed" || Backend.stateName === "failed") && Backend.startupFailure === ""
            tone: Backend.stateName === "failed" ? "negative" : "warning"
            text: Backend.stateName === "failed"
                  ? i18n("The backend could not be started: %1", Backend.lastError)
                  : i18n("The backend stopped unexpectedly (%1). Restarting…", Backend.lastError)
            QQC2.Button {
                visible: Backend.stateName === "failed"
                text: i18nc("@action:button", "Restart")
                icon.name: "view-refresh"
                implicitHeight: Tokens.controlHeightSmall
                onClicked: Backend.restart()
            }
        }

        // Everything written into the bucket would be deleted a day later;
        // the backend refuses such writes until the emptying is stopped.
        MessageBanner {
            objectName: "browserEmptyingBanner"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            visible: page.bucket !== "" && page.bucketEmptySince !== ""
            tone: "warning"
            text: (page.bucketEmptyExpected !== ""
                   ? i18n("The provider has been emptying this bucket since %1 and deletes everything in it, also anything written now; it should be empty around %2. Uploads, copies and new folders into it are refused until the emptying is stopped.",
                          Format.day(page.bucketEmptySince), Format.day(page.bucketEmptyExpected))
                   : i18n("The provider has been emptying this bucket since %1 and deletes everything in it, also anything written now. Uploads, copies and new folders into it are refused until the emptying is stopped.",
                          Format.day(page.bucketEmptySince)))
                  + " " + i18n("Stopping keeps what is still there; what the provider has deleted already does not come back.")
            QQC2.Button {
                objectName: "browserStopEmptying"
                text: i18nc("@action:button", "Stop Emptying")
                icon.name: "dialog-cancel"
                implicitHeight: Tokens.controlHeightSmall
                onClicked: page.stopEmptying()
            }
        }

        // A setting bucket.info could not read is unknown, not off: what
        // depends on it stays hidden, and this says why.
        MessageBanner {
            id: unreadableBanner
            objectName: "browserUnreadableBanner"
            // Closed for the note as it is; a different note shows again.
            property string closedNote: ""
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            visible: page.bucket !== "" && page.unreadableNote !== "" && closedNote !== page.unreadableNote
            tone: "info"
            showCloseButton: true
            text: page.unreadableNote
            onCloseRequested: closedNote = page.unreadableNote
        }

        MessageBanner {
            id: errorBanner
            objectName: "errorBanner"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            tone: "negative"
            showCloseButton: true
            visible: false
            onCloseRequested: visible = false
            QQC2.Button {
                objectName: "notStartedShow"
                visible: page.notStarted.length > 1
                text: i18nc("@action:button", "Show Them")
                icon.name: "view-list-details"
                implicitHeight: Tokens.controlHeightSmall
                onClicked: notStartedDialog.open()
            }
        }

        // The listing is that of a key list: what it found nothing for, and
        // the way back to the folder.
        MessageBanner {
            objectName: "keyListBanner"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            visible: page.mode === "objects" && objects.keyList !== ""
            tone: objects.missingKeys.length > 0 ? "warning" : "info"
            text: objects.missingKeys.length === 0
                  ? i18n("Showing the objects of a list. Select them to download them.")
                  : i18np("Showing the objects of a list. Nothing was found for %2.",
                          "Showing the objects of a list. Nothing was found for %1 lines: %2.",
                          objects.missingKeys.length,
                          objects.missingKeys.slice(0, 5).join(", ")
                          + (objects.missingKeys.length > 5 ? ", …" : ""))
            RowLayout {
                spacing: Tokens.spacing
                QQC2.Button {
                    objectName: "keyListEdit"
                    text: i18nc("@action:button", "Edit List…")
                    icon.name: "document-edit"
                    implicitHeight: Tokens.controlHeightSmall
                    onClicked: page.openKeyList()
                }
                QQC2.Button {
                    objectName: "keyListCopyMissing"
                    visible: objects.missingKeys.length > 0
                    text: i18nc("@action:button", "Copy Not Found")
                    icon.name: "edit-copy"
                    implicitHeight: Tokens.controlHeightSmall
                    onClicked: keyListClipboard.copy(objects.missingKeys.join("\n"))
                }
                QQC2.Button {
                    objectName: "keyListClear"
                    text: i18nc("@action:button", "Back to Folder")
                    icon.name: "go-previous"
                    implicitHeight: Tokens.controlHeightSmall
                    onClicked: objects.keyList = ""
                }
            }
        }

        // What the last upload or folder download left out, until closed.
        MessageBanner {
            id: skippedBanner
            objectName: "skippedBanner"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            tone: "warning"
            showCloseButton: true
            visible: false
            onCloseRequested: visible = false
            QQC2.Button {
                text: i18nc("@action:button", "Show Files")
                icon.name: "view-list-details"
                implicitHeight: Tokens.controlHeightSmall
                onClicked: skippedDialog.open()
            }
        }

        // Copies no dialog shows: their progress, then their outcome until
        // closed.
        Repeater {
            model: page.backgroundCopies
            delegate: MessageBanner {
                id: copyBanner
                required property var modelData
                readonly property var copy: modelData
                readonly property bool running: copy.state === "running"
                readonly property string from: copy.bucket + "/" + copy.prefix
                readonly property string to: (copy.destConnectionId ? copyDialog.connectionName(copy.destConnectionId) + ": " : "")
                                             + copy.destBucket + "/" + copy.destPrefix
                objectName: "backgroundCopyBanner"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                Layout.margins: Tokens.spacing
                tone: running ? "info" : copy.interrupted || copy.state !== "done" || copy.failed > 0 ? "warning" : "positive"
                showCloseButton: !running
                title: copy.mode === "move" ? i18n("Move from “%1” to “%2”", from, to) : i18n("Copy from “%1” to “%2”", from, to)
                text: {
                    if (copy.interrupted)
                        return copyDialog.interruptedText(copy.mode, from, to, copy)
                    if (running)
                        return i18nc("%1 done of %2 objects, %3 size", "%1 of %2 objects · %3",
                                     copy.copied + copy.failed, copy.total, Format.size(copy.bytes))
                    const lines = [copyDialog.outcomeText(copy)]
                    for (const e of copy.errors.slice(0, 10))
                        lines.push(e.key + " — " + BackendTexts.errorText(e))
                    if (copy.errors.length > 10 || copy.errorsTruncated)
                        lines.push("…")
                    return lines.join("\n")
                }
                onCloseRequested: page.closeBackgroundCopy(copy.id)
                QQC2.Button {
                    visible: copyBanner.running
                    text: i18nc("@action:button", "Stop")
                    icon.name: "dialog-cancel"
                    implicitHeight: Tokens.controlHeightSmall
                    onClicked: Api.copyCancel({ id: copyBanner.copy.id }, () => {})
                }
            }
        }
    }

    HistoryButtons {
        objectName: "historyButtons"
        enabled: page.hasLocation
        onBackRequested: page.goBack()
        onForwardRequested: page.goForward()
    }

    // Not a Shortcut: Kirigami's PageRow owns Alt+Left/Right (StandardKey.Back
    // and Forward) for its own pages, and two shortcuts on one key are
    // ambiguous, so neither fires. Nor Keys.onPressed: a ScrollView on the way
    // up from the focused list takes Left/Right for itself. The override comes
    // up to the page once per key press while the focus is in it, and taking
    // it leaves PageRow the keys elsewhere. Explicit keys, since
    // StandardKey.Back also means Backspace on some platforms (that is Up here).
    // Alt+Up goes along for the same reason.
    function navigationStep(event) {
        if (!hasLocation)
            return null
        if (event.key === Qt.Key_Back)
            return () => goBack()
        if (event.key === Qt.Key_Forward)
            return () => goForward()
        if ((event.modifiers & ~Qt.KeypadModifier) !== Qt.AltModifier)
            return null
        switch (event.key) {
        case Qt.Key_Left: return () => goBack()
        case Qt.Key_Right: return () => goForward()
        case Qt.Key_Up: return () => objects.up()
        }
        return null
    }
    Keys.onShortcutOverride: event => {
        const step = navigationStep(event)
        event.accepted = step !== null
        if (step)
            step()
    }


    QQC2.SplitView {
        anchors.fill: parent
        orientation: Qt.Horizontal

        ConnectionsSidebar {
            id: sidebar
            objectName: "connectionsSidebar"
            QQC2.SplitView.preferredWidth: Kirigami.Units.gridUnit * 15
            QQC2.SplitView.minimumWidth: Kirigami.Units.gridUnit * 10
            currentConnectionId: page.connectionId
            currentBucket: page.bucket
            onBucketActivated: (connId, connName, summary, bucketName, versioning) => page.openBucket(connId, connName, summary, bucketName, versioning)
            onVersioningChanged: (connId, bucketName, status) => {
                if (connId === page.connectionId && bucketName === page.bucket) {
                    page.bucketVersioning = status
                    deletedCounter.reload()
                }
            }
            onConnectionRemoved: connId => page.closeConnection(connId)
            onEmptyingChanged: (connId, bucketName) => {
                if (connId === page.connectionId && bucketName === page.bucket)
                    page.loadBucketInfo()
            }
            objectsDropEnabled: page.serverCopy
            onObjectsDropped: (json, connId, bucketName, copy) => page.dropObjects(json, connId, bucketName, "", copy)
            onBucketGone: (connId, bucketName) => {
                if (connId !== page.connectionId || bucketName !== page.bucket)
                    return
                page.closeBucket()
                page.showError(i18n("The bucket “%1” no longer exists.", bucketName))
            }
            onErrorOccurred: message => page.showError(message)
        }

        // Path, view modes, actions, the listing and its properties.
        Rectangle {
            QQC2.SplitView.fillWidth: true
            QQC2.SplitView.minimumWidth: Kirigami.Units.gridUnit * 20
            Kirigami.Theme.colorSet: Kirigami.Theme.View
            Kirigami.Theme.inherit: false
            color: Kirigami.Theme.backgroundColor

            ColumnLayout {
                anchors.fill: parent
                spacing: 0

                // Path bar: history, breadcrumbs, bucket key, view mode.
                QQC2.Control {
                    objectName: "pathBar"
                    Layout.fillWidth: true
                    visible: page.hasLocation
                    leftPadding: Tokens.spacingSmall + Tokens.spacing
                    rightPadding: Tokens.pageMargin
                    topPadding: Tokens.px(10) - Tokens.spacingSmall
                    bottomPadding: Tokens.px(10) - Tokens.spacingSmall + 1
                    background: Rectangle {
                        color: Kirigami.Theme.backgroundColor
                        Kirigami.Separator {
                            anchors.left: parent.left
                            anchors.right: parent.right
                            anchors.bottom: parent.bottom
                        }
                    }

                    contentItem: RowLayout {
                        spacing: Tokens.spacing

                        RowLayout {
                            spacing: 0
                            NavButton {
                                objectName: "backButton"
                                icon.name: "go-previous"
                                enabled: page.backStack.length > 0
                                text: i18nc("@action:button", "Back")
                                onClicked: page.goBack()
                            }
                            NavButton {
                                objectName: "forwardButton"
                                icon.name: "go-next"
                                enabled: page.forwardStack.length > 0
                                text: i18nc("@action:button", "Forward")
                                onClicked: page.goForward()
                            }
                            NavButton {
                                icon.name: "go-up"
                                enabled: objects.prefix !== ""
                                text: i18nc("@action:button", "Up")
                                onClicked: objects.up()
                            }
                        }

                        Flow {
                            id: crumbs
                            objectName: "breadcrumbs"
                            Layout.fillWidth: true
                            Layout.alignment: Qt.AlignVCenter
                            spacing: Tokens.spacingSmall

                            component Chevron: QQC2.Label {
                                text: "›"
                                font.pointSize: Tokens.pointSize(14)
                                color: Tokens.secondaryText(Kirigami.Theme)
                            }

                            // The connection above the bucket: no place of its own to go to.
                            RowLayout {
                                visible: page.bucket !== ""
                                spacing: Tokens.spacingSmall
                                QQC2.Label {
                                    text: page.connectionName
                                    font.pointSize: Tokens.pointSize(14)
                                    color: Tokens.secondaryText(Kirigami.Theme)
                                }
                                Chevron {}
                            }
                            Repeater {
                                model: objects.breadcrumbs
                                delegate: RowLayout {
                                    id: crumb
                                    required property var modelData
                                    required property int index
                                    readonly property bool last: index === objects.breadcrumbs.length - 1
                                    spacing: Tokens.spacingSmall
                                    Chevron { visible: crumb.index > 0 }
                                    Kirigami.LinkButton {
                                        visible: !crumb.last
                                        text: crumb.modelData.name
                                        font.pointSize: Tokens.pointSize(14)
                                        onClicked: objects.prefix = crumb.modelData.prefix
                                    }
                                    QQC2.Label {
                                        visible: crumb.last
                                        text: crumb.modelData.name
                                        font.pointSize: Tokens.pointSize(14)
                                        font.weight: Font.DemiBold
                                    }
                                }
                            }
                        }

                        QQC2.Button {
                            objectName: "bucketKeyButton"
                            visible: page.sseCSupported && page.mode === "objects" && objects.encryptionChecks
                            implicitHeight: Tokens.controlHeightSmall
                            icon.name: "object-locked"
                            text: page.bucketKeyId !== "" && page.keyNames[page.bucketKeyId]
                                  ? i18nc("@action:button %1 key name", "Bucket: %1", page.keyNames[page.bucketKeyId])
                                  : i18nc("@action:button", "Bucket: no key")
                            QQC2.ToolTip.text: i18n("The key new uploads to this bucket are encrypted with. Opens the encryption settings.")
                            QQC2.ToolTip.visible: hovered
                            QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                            onClicked: applicationWindow().showBucketEncryption(page.connectionId, page.bucket)
                        }

                        SegmentedControl {
                            currentValue: page.mode
                            model: [
                                { value: "objects", objectName: "modeObjects",
                                  text: i18nc("@option:radio view mode", "Objects") },
                                { value: "versions", objectName: "modeVersions",
                                  text: i18nc("@option:radio view mode", "All Versions"),
                                  enabled: page.hasVersions, visible: page.versioningSupported,
                                  toolTip: page.hasVersions ? "" : i18n("Versioning has never been enabled for this bucket") },
                                { value: "deleted", objectName: "modeDeleted",
                                  text: deletedCounter.count > 0 || deletedCounter.hasMore
                                        ? i18nc("@option:radio view mode, %1 = count", "Deleted · %1", deletedCounter.count + (deletedCounter.hasMore ? "+" : ""))
                                        : i18nc("@option:radio view mode", "Deleted"),
                                  enabled: page.hasVersions, visible: page.versioningSupported }
                            ]
                            onActivated: value => page.mode = value
                        }
                    }
                }

                // Actions on the folder and the selection.
                QQC2.Control {
                    objectName: "actionBar"
                    Layout.fillWidth: true
                    visible: page.hasLocation
                    leftPadding: Tokens.pageMargin
                    rightPadding: Tokens.pageMargin
                    topPadding: Tokens.spacing
                    bottomPadding: Tokens.spacing + 1
                    background: Rectangle {
                        color: Kirigami.Theme.backgroundColor
                        Kirigami.Separator {
                            anchors.left: parent.left
                            anchors.right: parent.right
                            anchors.bottom: parent.bottom
                        }
                    }

                    contentItem: RowLayout {
                        spacing: Tokens.spacingMedium

                        AccentButton {
                            action: uploadAction
                            QQC2.ToolTip.text: uploadAction.tooltip
                            QQC2.ToolTip.visible: hovered && uploadAction.tooltip !== ""
                        }
                        ActionButton { action: downloadAction }
                        ActionButton { action: newFolderAction }
                        ActionButton { action: synchronizeAction }
                        ActionButton { action: pasteAction }
                        QQC2.Button {
                            id: moreButton
                            objectName: "moreActionsButton"
                            visible: copyToAction.visible || moveToAction.visible || bucketSettingsAction.visible
                            implicitHeight: Tokens.controlHeight
                            icon.name: "overflow-menu"
                            display: QQC2.AbstractButton.IconOnly
                            text: i18nc("@action:button", "More Actions")
                            QQC2.ToolTip.text: text
                            QQC2.ToolTip.visible: hovered
                            QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                            onClicked: moreMenu.popup(moreButton, 0, moreButton.height)

                            QQC2.Menu {
                                id: moreMenu
                                QQC2.MenuItem {
                                    action: copyToAction
                                    visible: copyToAction.visible
                                    height: visible ? implicitHeight : 0
                                }
                                QQC2.MenuItem {
                                    action: moveToAction
                                    visible: moveToAction.visible
                                    height: visible ? implicitHeight : 0
                                }
                                QQC2.MenuSeparator {
                                    visible: bucketSettingsAction.visible && copyToAction.visible
                                    height: visible ? implicitHeight : 0
                                }
                                QQC2.MenuItem {
                                    action: bucketSettingsAction
                                    visible: bucketSettingsAction.visible
                                    height: visible ? implicitHeight : 0
                                }
                            }
                        }
                        ActionButton {
                            objectName: "exportListButton"
                            action: exportListAction
                            display: QQC2.AbstractButton.IconOnly
                            QQC2.ToolTip.text: exportListAction.text + "\n" + exportListAction.tooltip
                        }
                        ActionButton {
                            action: refreshAction
                            display: QQC2.AbstractButton.IconOnly
                        }
                        Item { Layout.fillWidth: true }
                        AccentButton {
                            kind: "destructiveOutline"
                            action: deleteAction
                        }
                    }
                }

                // Encryption check of the rows in view
                QQC2.Control {
                    objectName: "encryptionBar"
                    Layout.fillWidth: true
                    visible: page.hasLocation && page.mode === "objects" && objects.visibleObjects > 0
                             && objects.encryptionChecks
                    Kirigami.Theme.colorSet: Kirigami.Theme.Window
                    Kirigami.Theme.inherit: false
                    leftPadding: Tokens.pageMargin
                    rightPadding: Tokens.pageMargin
                    topPadding: Tokens.spacingMedium
                    bottomPadding: Tokens.spacingMedium + 1
                    background: Rectangle {
                        color: Kirigami.Theme.backgroundColor
                        Kirigami.Separator {
                            anchors.left: parent.left
                            anchors.right: parent.right
                            anchors.bottom: parent.bottom
                        }
                    }

                    contentItem: RowLayout {
                        spacing: Tokens.spacingLarge

                        QQC2.BusyIndicator {
                            running: objects.encryptionChecking
                            visible: running
                            implicitHeight: Tokens.iconSize + Tokens.spacingSmall
                            implicitWidth: implicitHeight
                            padding: 0
                        }
                        QQC2.Label {
                            objectName: "encryptionProgressLabel"
                            text: i18nc("%1 checked, %2 visible objects", "Encryption of the visible objects: %1 of %2",
                                        objects.visibleKnown, objects.visibleObjects)
                        }
                        ThinProgress {
                            value: objects.visibleObjects > 0 ? objects.visibleKnown / objects.visibleObjects : 0
                            Layout.preferredWidth: Tokens.px(200)
                            Layout.minimumWidth: Tokens.px(60)
                        }
                        HintLabel {
                            text: objects.encryptionPaused
                                  ? i18n("Checking is stopped")
                                  : i18np("%1 HEAD request, up to 4 at a time", "%1 HEAD requests, up to 4 at a time", objects.encryptionRequests)
                            wrapMode: Text.NoWrap
                            elide: Text.ElideRight
                            Layout.fillWidth: true
                        }
                        QQC2.Button {
                            objectName: "encryptionPause"
                            implicitHeight: Tokens.px(28)
                            text: objects.encryptionPaused ? i18nc("@action:button", "Resume") : i18nc("@action:button", "Stop")
                            icon.name: objects.encryptionPaused ? "media-playback-start" : "media-playback-stop"
                            visible: objects.encryptionPaused || objects.encryptionChecking
                            onClicked: objects.encryptionPaused ? objects.resumeEncryptionCheck() : objects.pauseEncryptionCheck()
                        }
                        QQC2.Button {
                            objectName: "checkPrefix"
                            implicitHeight: Tokens.px(28)
                            text: i18nc("@action:button", "Check Whole Folder…")
                            icon.name: "system-search"
                            onClicked: scanDialog.start(page.connectionId, page.bucket, objects.prefix)
                        }
                    }
                }

                QQC2.SplitView {
                    Layout.fillWidth: true
                    Layout.fillHeight: true
                    orientation: Qt.Horizontal

                    ColumnLayout {
                        QQC2.SplitView.fillWidth: true
                        QQC2.SplitView.minimumWidth: Kirigami.Units.gridUnit * 16
                        spacing: 0

                        StackLayout {
                            Layout.fillWidth: true
                            Layout.fillHeight: true
                            currentIndex: page.mode === "versions" ? 1 : page.mode === "deleted" ? 2 : 0

                            ObjectTable {
                                id: table
                                objectName: "objectTable"
                                model: objects
                                serverCopy: page.serverCopy
                                canMove: page.canMove
                                writesRefused: page.writesRefused
                                onCopyToRequested: page.copySelection("copy")
                                onMoveToRequested: page.copySelection("move")
                                onClipRequested: cut => page.clipSelection(cut)
                                onPasteRequested: page.paste()
                                onRefreshRequested: refreshAction.trigger()
                                onExportListRequested: exportListAction.trigger()
                                onObjectsDropped: (json, destPrefix, copy) => page.dropObjects(json, page.connectionId, page.bucket, destPrefix, copy)
                                keyNames: page.keyNames
                                hasBucket: page.hasLocation
                                classColumn: page.storageClasses
                                encryptionColumn: page.encryption
                                searching: objects.searchText !== "" || objects.keyList !== ""
                                onDownloadRequested: page.downloadSelection()
                                onDeleteRequested: page.deleteSelection()
                                onFilesDropped: urls => Transfers.upload(page.connectionId, page.bucket, objects.prefix, urls)
                            }
                            VersionTable {
                                model: versionsModel
                                onFolderActivated: prefix => objects.prefix = prefix
                                onKeySelected: key => page.historyKey = key
                            }
                            DeletedTable {
                                model: deletedModel
                                writesRefused: page.writesRefused
                                connectionId: page.connectionId
                                bucket: page.bucket
                                onKeySelected: key => page.historyKey = key
                                onChanged: page.refreshAll()
                            }
                        }

                        Kirigami.Separator {
                            Layout.fillWidth: true
                            visible: listingSummary.visible
                        }
                        HintLabel {
                            id: listingSummary
                            objectName: "listingSummary"
                            Layout.fillWidth: true
                            visible: text !== ""
                            leftPadding: Tokens.pageMargin
                            rightPadding: Tokens.pageMargin
                            topPadding: Tokens.px(10)
                            bottomPadding: Tokens.px(10)
                            elide: Text.ElideRight
                            wrapMode: Text.NoWrap
                            text: !page.hasLocation ? ""
                                  : page.mode === "deleted" ? i18np("%1 deleted object", "%1 deleted objects", deletedModel.count) + (deletedModel.hasMore ? "+" : "")
                                  : page.mode === "versions" ? i18np("%1 entry", "%1 entries", versionsModel.count) + (versionsModel.hasMore ? "+" : "")
                                  : i18np("%1 folder", "%1 folders", objects.folderCount) + ", "
                                    + i18np("%1 object", "%1 objects", objects.objectCount) + " · " + Format.size(objects.totalSize)
                                    + (objects.hasMore ? " · " + i18n("more on scroll") : "")
                                    + (objects.objectCount > 0
                                       ? " · " + i18nc("%1 checked objects, %2 loaded objects",
                                                       "encryption checked: %1 of %2 (unchecked is not unencrypted)",
                                                       objects.encryptionKnown, objects.objectCount)
                                       : "")
                        }
                    }

                    StackLayout {
                        QQC2.SplitView.preferredWidth: Kirigami.Units.gridUnit * 18
                        QQC2.SplitView.minimumWidth: Kirigami.Units.gridUnit * 12
                        visible: page.hasLocation && page.width > Kirigami.Units.gridUnit * 50
                        currentIndex: page.mode === "objects" ? 0 : 1

                        PropertiesPanel {
                            id: properties
                            objectName: "propertiesPanel"
                            keys: page.keyList
                            bucketKeyId: page.bucketKeyId
                            onEncryptionFound: (key, mode, keyId) => objects.setEncryption(key, mode, keyId)
                            connectionId: objects.connectionId
                            bucket: objects.bucket
                            versioned: page.hasVersions
                            objectLock: page.bucketObjectLock && Profiles.available(page.profile, "objectLock")
                            lockLimits: Profiles.params(page.profile, "objectLock")
                            canOpenPolicy: Profiles.available(page.profile, "policies")
                            onPolicyRequested: applicationWindow().showBucketSettings(page.connectionId, page.bucket, "policies")
                            item: !objects.stale && objects.selectedCount === 1 && objects.currentRow >= 0 ? objects.get(objects.currentRow) : null
                            onDownloadRequested: page.downloadSelection()
                            onHistoryRequested: key => page.showHistory(key)
                        }
                        VersionHistoryPanel {
                            objectName: "historyPanel"
                            objectLock: page.bucketObjectLock && Profiles.available(page.profile, "objectLock")
                            canOpenPolicy: Profiles.available(page.profile, "policies")
                            onPolicyRequested: applicationWindow().showBucketSettings(page.connectionId, page.bucket, "policies")
                            connectionId: page.connectionId
                            bucket: page.bucket
                            key: page.mode === "objects" ? "" : page.historyKey
                            writesRefused: page.writesRefused
                            onChanged: page.refreshAll()
                        }
                    }
                }
            }
        }
    }

    footer: StatusFooter {
        connectionName: page.connectionName
        connectionSummary: page.connectionSummary
    }

    EncryptionScanDialog {
        id: scanDialog
        objectName: "scanDialog"
        keyNames: page.keyNames
        onChecked: objects.reload()
    }

    FileDialog {
        id: uploadDialog
        title: i18nc("@title:window", "Upload Files")
        fileMode: FileDialog.OpenFiles
        property var destination: ({})
        onAccepted: Transfers.upload(destination.connectionId, destination.bucket, destination.prefix, selectedFiles)
    }

    FolderDialog {
        id: downloadDialog
        title: i18nc("@title:window", "Download To")
        property var source: ({})
        onAccepted: {
            const keys = source.keys
            const prefixes = source.prefixes
            // A key picked in the properties panel but not remembered still reads this one object.
            if (keys.length === 1 && prefixes.length === 0 && source.keyId !== "")
                Transfers.downloadVersions(source.connectionId, source.bucket,
                                           [{ key: keys[0], versionId: "", keyId: source.keyId }], selectedFolder)
            else if (keys.length > 0)
                Transfers.download(source.connectionId, source.bucket, keys, selectedFolder)
            if (prefixes.length > 0)
                Transfers.downloadFolders(source.connectionId, source.bucket, prefixes, selectedFolder)
        }
    }

    FileDialog {
        id: exportSaveDialog
        title: i18nc("@title:window", "Export File List")
        fileMode: FileDialog.SaveFile
        defaultSuffix: "csv"
        nameFilters: [i18n("CSV files (*.csv)"), i18n("All files (*)")]
        currentFolder: StandardPaths.writableLocation(StandardPaths.DocumentsLocation)
        property var source: ({})
        onAccepted: exportDialog.start(source.connectionId, source.bucket, source.prefix,
                                       decodeURIComponent(selectedFile.toString().replace(/^file:\/\//, "")))
    }

    ExportListDialog {
        id: exportDialog
        objectName: "exportDialog"
    }

    FindByListDialog {
        id: findByListDialog
        objectName: "findByListDialog"
        onListChosen: list => {
            searchField.text = ""
            objects.keyList = list
        }
    }

    // TextEdit as a portable clipboard writer.
    TextEdit {
        id: keyListClipboard
        visible: false
        function copy(text) {
            keyListClipboard.text = text
            keyListClipboard.selectAll()
            keyListClipboard.copy()
        }
    }

    NewFolderDialog {
        id: newFolderDialog
        objectName: "newFolderDialog"
        connectionId: page.connectionId
        bucket: page.bucket
        parentPrefix: objects.prefix
        onCreated: objects.reload()
    }

    UploadConflictDialog {
        id: uploadConflictDialog
        objectName: "uploadConflictDialog"
    }

    AppDialog {
        id: notStartedDialog
        objectName: "notStartedDialog"
        title: i18nc("@title:dialog", "Not Started")
        preferredWidth: Kirigami.Units.gridUnit * 32
        cancelText: i18nc("@action:button", "Close")

        ColumnLayout {
            QQC2.Label {
                objectName: "notStartedItems"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                wrapMode: Text.WrapAnywhere
                textFormat: Text.PlainText
                text: page.notStarted.slice(0, page.notStartedShown).map(f => i18n("%1: %2", f.what, f.text)).join("\n\n")
                      + (page.notStarted.length > page.notStartedShown ? "\n…" : "")
            }
        }
    }

    SkippedDialog {
        id: skippedDialog
        objectName: "skippedDialog"
    }

    Connections {
        target: Transfers
        function onUploadConflicts(connectionId, bucket, keyPrefix, urls, conflicts, truncated, requiresReplace) {
            uploadConflictDialog.ask(connectionId, bucket, keyPrefix, urls, conflicts, truncated, requiresReplace)
        }
    }

    CopyMoveDialog {
        id: copyDialog
        objectName: "copyDialog"
        // Pasted from ObjectClipboard: a move that went through empties it.
        property bool fromClipboard: false
        onDetached: copy => page.showBackgroundCopy(copy)
        onFinished: copy => {
            if (fromClipboard && copy.mode === "move" && copy.state === "done" && copy.failed === 0 && copy.skipped === 0)
                ObjectClipboard.clear()
            page.refreshAll()
        }
    }

    DeleteObjectsDialog {
        id: deleteDialog
        objectName: "deleteDialog"
        onFinished: page.refreshAll()
    }
}
