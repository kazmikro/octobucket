// SPDX-License-Identifier: Apache-2.0
// Copies or moves objects and folders to a folder of a bucket, of this
// connection or of another one (copy.*). choose() lets the user pick the destination; confirm() has it
// fixed (a drop, a paste) and only asks, or with autoStart starts once the
// backend's check passes. Existing objects are asked about, progress comes
// from "copy" notifications. A running copy keeps the dialog open until it
// ends or is stopped; one let go of anyway is stopped and handed on
// (detached) so its outcome is still shown.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

AppDialog {
    id: dialog

    // The selection: {connectionId, bucket, prefix, keys, prefixes}
    property var source: ({ connectionId: "", bucket: "", prefix: "", keys: [], prefixes: [] })
    // "copy" | "move"
    property string mode: "copy"
    property string destConnectionId
    property string destBucket
    property string destPrefix
    // destPrefix was typed rather than picked from a listing: the backend
    // then refuses spellings it would have to guess at.
    property bool destTyped: false
    // The destination is given (paste, drop): no picker.
    property bool compact: false
    property bool autoStart: false
    // The connection has no buckets (its profile says so): keys are paths of
    // the connection, and nothing of buckets (versioning) applies.
    readonly property bool bucketless: Profiles.addressing(Profiles.get(source.connectionId, "")) === "paths"
    readonly property bool destBucketless: Profiles.addressing(Profiles.get(destConnectionId, "")) === "paths"
    // The destination is in another connection: the objects pass through
    // this computer.
    readonly property bool across: destConnectionId !== "" && destConnectionId !== source.connectionId
    // The connections the destination can be in: [{id, name}].
    property var connections: []
    // id → name of every connection listed so far: kept for the banners of
    // copies the dialog let go of.
    property var connectionNames: ({})

    // "choose" | "starting" | "running" | "done" | "interrupted" (the
    // backend stopped while it ran: what it did is unknown)
    property string phase: "choose"
    property bool checking: false
    // The problem copy.check reports ("" if none).
    property string reason: ""
    property string error: ""
    property var outcome: null
    property string copyId: ""
    property int startSeq: 0
    property bool cancelStarting: false
    property var callId: 0
    property int checkSeq: 0
    property int listSeq: 0
    // "copy" notifications that arrived before copy.start answered, by id.
    property var early: ({})
    property var buckets: []
    property var folders: []
    property bool foldersLoading: false

    readonly property int itemCount: source.keys.length + source.prefixes.length
    readonly property bool canStart: phase === "choose" && !checking && reason === "" && error === ""
                                     && (destBucket !== "" || destBucketless)
    readonly property string destLabel: (across ? connectionName(destConnectionId) + ": " : "")
                                        + (destBucketless ? "" : destBucket) + "/" + destPrefix

    signal finished(var copy)
    // A running copy the dialog let go of (hidden or reused while it ran):
    // it is being stopped, its outcome comes as "copy" notifications.
    signal detached(var copy)

    function choose(src, m, bucketName, prefix) {
        prepare(src, m)
        compact = false
        destConnectionId = src.connectionId
        destBucket = bucketName
        destPrefix = prefix
        open()
        loadConnections()
        loadBuckets()
        listFolders()
        check()
    }

    function loadConnections() {
        const src = source
        Api.connectionList({}, (r, err) => {
            if (err)
                return
            const names = Object.assign({}, dialog.connectionNames)
            for (const c of r.items)
                names[c.id] = c.name
            dialog.connectionNames = names
            if (dialog.source === src)
                dialog.connections = r.items.map(c => ({ id: c.id, name: c.name }))
        })
    }

    function connectionName(id) {
        return connectionNames[id] || ""
    }

    function loadBuckets() {
        const src = source
        const connId = destConnectionId
        Profiles.load(connId, "", (profile, err) => {
            if (err || Profiles.addressing(profile) === "paths")
                return
            Api.bucketList({ connectionId: connId }, (r, err) => {
                if (!err && dialog.source === src && dialog.destConnectionId === connId)
                    dialog.buckets = r.items.map(b => b.name)
            })
        })
    }

    // The user picked the connection of the destination: its root, or the
    // bucket of the selection in the selection's connection.
    function chooseConnection(id) {
        if (id === destConnectionId)
            return
        destConnectionId = id
        buckets = id === source.connectionId ? [source.bucket] : []
        destBucket = id === source.connectionId ? source.bucket : ""
        destPrefix = ""
        destTyped = false
        folders = []
        loadBuckets()
        destinationChanged()
    }

    // dest: {connectionId, bucket, prefix}.
    function confirm(src, m, dest, start) {
        prepare(src, m)
        compact = true
        autoStart = !!start
        destConnectionId = dest.connectionId
        destBucket = dest.bucket
        destPrefix = dest.prefix
        open()
        if (across)
            loadConnections()
        check()
    }

    function prepare(src, m) {
        if (phase === "running")
            detach()
        else if (phase === "starting")
            Backend.cancel(callId)
        ++checkSeq
        ++listSeq
        ++startSeq
        checkTimer.stop()
        listTimer.stop()
        source = src
        mode = m
        phase = "choose"
        checking = true
        reason = ""
        error = ""
        outcome = null
        copyId = ""
        autoStart = false
        destTyped = false
        buckets = [src.bucket]
        folders = []
        connections = []
    }

    function input() {
        return {
            connectionId: source.connectionId, bucket: source.bucket, prefix: source.prefix,
            keys: source.keys, prefixes: source.prefixes,
            destConnectionId: destConnectionId, destBucket: destBucket, destPrefix: destPrefix,
            destTyped: destTyped, mode: mode
        }
    }

    function check() {
        checkTimer.stop()
        const seq = ++checkSeq
        if (destBucket === "" && !destBucketless) {
            // No bucket picked yet, or the profile of the destination's
            // connection still loads (destBucketless then checks again).
            checking = false
            reason = ""
            error = ""
            return
        }
        checking = true
        Api.copyCheck(input(), (r, err) => {
            if (seq !== dialog.checkSeq || !dialog.visible || dialog.phase !== "choose")
                return
            dialog.checking = false
            dialog.error = err ? BackendTexts.errorText(err) : ""
            dialog.reason = err ? "" : (r.reason || "")
            if (dialog.autoStart && dialog.canStart) {
                dialog.autoStart = false
                dialog.begin("ask")
            }
        })
    }

    // The destination changed: checked again once typing pauses.
    function destinationChanged() {
        if (!opened || phase !== "choose")
            return
        ++checkSeq
        ++listSeq
        checking = true
        checkTimer.restart()
        if (!compact)
            listTimer.restart()
    }

    function listFolders() {
        const seq = ++listSeq
        if (destBucket === "" && !destBucketless) {
            folders = []
            return
        }
        let p = destPrefix
        if (p !== "" && !p.endsWith("/"))
            p += "/"
        foldersLoading = true
        const params = { connectionId: destConnectionId, prefix: p, pageSize: 1000 }
        if (destBucket !== "")
            params.bucket = destBucket
        Api.objectList(params, (r, err) => {
            if (seq !== dialog.listSeq)
                return
            dialog.foldersLoading = false
            dialog.folders = err ? [] : r.prefixes
        })
    }

    function parentOf(p) {
        const last = p.endsWith("/") ? p.slice(0, -1) : p
        return last.slice(0, last.lastIndexOf("/") + 1)
    }

    // policy: "ask" first; "skip" or "replace" once the user has answered.
    function begin(policy) {
        if (!visible || !canStart)
            return
        const seq = ++startSeq
        phase = "starting"
        cancelStarting = false
        error = ""
        early = {}
        const params = input()
        const target = JSON.stringify(params)
        params.onConflict = policy
        callId = Api.copyStart(params, (r, err) => {
            if (seq !== dialog.startSeq || dialog.phase !== "starting") {
                if (!err && r.copy && r.copy.state === "running") {
                    Api.copyCancel({ id: r.copy.id }, () => {})
                    dialog.detached(dialog.early[r.copy.id] || r.copy)
                }
                return
            }
            if (err && err.kind === "backendCrashed") {
                dialog.interrupt()
                return
            }
            if (err) {
                dialog.phase = "choose"
                if (err.kind !== "canceled")
                    dialog.error = BackendTexts.errorText(err)
                return
            }
            if (!r.copy) {
                dialog.phase = "choose"
                if (dialog.cancelStarting)
                    return
                conflictDialog.target = target
                conflictDialog.requestSeq = seq
                conflictDialog.askCopy(dialog.mode, dialog.destConnectionId, dialog.destBucket, dialog.destPrefix,
                                       r.conflicts, !!r.conflictsTruncated, !!r.requiresReplace)
                return
            }
            dialog.copyId = r.copy.id
            dialog.phase = "running"
            // The copy may have moved on (or ended) before this answer came.
            dialog.applyProgress(dialog.early[r.copy.id] || r.copy)
            if (dialog.cancelStarting && dialog.phase === "running")
                dialog.stop()
        })
    }

    function applyProgress(c) {
        outcome = c
        if (c.state === "running")
            return
        phase = "done"
        finished(c)
        if (compact && c.state === "done" && c.failed === 0)
            close()
    }

    // Lets go of the running copy: it is stopped, and whoever takes the
    // detached signal shows its outcome.
    function detach() {
        const c = outcome
        Api.copyCancel({ id: copyId }, () => {})
        copyId = ""
        phase = "choose"
        if (c)
            detached(c)
    }

    function interrupt() {
        phase = "interrupted"
        copyId = ""
        cancelStarting = false
    }

    // c: the copy as last reported, or null if none was.
    function interruptedText(m, from, to, c) {
        const lines = [m === "move"
            ? i18n("The backend stopped while the objects were being moved, so the result is unknown: some objects may have been moved, and some may now be in both places. Check both “%1” and “%2” before trying again.", from, to)
            : i18n("The backend stopped while the objects were being copied, so the result is unknown: some objects may have been copied. Check “%1” before trying again.", to)]
        if (c)
            lines.push(i18nc("%1 done of %2 objects", "Last reported: %1 of %2 objects.", c.copied + c.failed, c.total))
        return lines.join("\n")
    }

    // What a finished copy did, one line each.
    function outcomeText(c) {
        const lines = []
        if (c.state === "canceled")
            lines.push(c.mode === "move" ? i18n("Stopped. What was moved before that stays moved.")
                                         : i18n("Stopped. What was copied before that stays copied."))
        if (c.state === "failed")
            lines.push(i18n("The copy failed: %1", c.message || ""))
        lines.push(i18np("%1 object copied (%2).", "%1 objects copied (%2).", c.copied, Format.size(c.bytes)))
        if (c.skipped > 0)
            lines.push(i18np("%1 existing object skipped.", "%1 existing objects skipped.", c.skipped))
        if (c.mode === "move")
            lines.push(i18np("%1 original deleted.", "%1 originals deleted.", c.deleted))
        if (c.kept > 0)
            lines.push(i18np("%1 object was copied, but the move stopped before its original was deleted: it is now in both places.",
                             "%1 objects were copied, but the move stopped before their originals were deleted: they are now in both places.", c.kept))
        if (c.failed > 0)
            lines.push(i18np("%1 object failed:", "%1 objects failed:", c.failed))
        return lines.join("\n")
    }

    function stop() {
        if (phase === "starting") {
            cancelStarting = true
            Backend.cancel(callId)
        } else if (phase === "running") {
            Api.copyCancel({ id: copyId }, (r, err) => {
                if (err && err.kind !== "conflict") // conflict: it has just ended
                    dialog.error = BackendTexts.errorText(err)
            })
        }
    }

    function selectionText() {
        const parts = []
        if (source.keys.length > 0)
            parts.push(i18np("%1 object", "%1 objects", source.keys.length))
        if (source.prefixes.length > 0)
            parts.push(i18np("%1 folder", "%1 folders", source.prefixes.length))
        return parts.join(i18nc("list separator", " and "))
    }

    title: mode === "move" ? i18nc("@title:dialog", "Move To") : i18nc("@title:dialog", "Copy To")
    preferredWidth: Kirigami.Units.gridUnit * 30
    readonly property bool inProgress: phase === "starting" || phase === "running"
    showCancel: !inProgress
    // A running copy is waited for or stopped, not hidden.
    cancelEnabled: !inProgress
    cancelText: phase === "done" || phase === "interrupted" ? i18nc("@action:button", "Close") : i18nc("@action:button", "Cancel")
    footerNote: inProgress ? (mode === "move" ? i18n("If stopped, what was already moved stays moved.")
                                              : i18n("If stopped, what was already copied stays copied."))
              : phase === "choose" && !compact ? i18n("Destination: %1", destLabel) : ""
    primaryAction: Kirigami.Action {
        text: dialog.mode === "move" ? i18nc("@action:button", "Move") : i18nc("@action:button", "Copy")
        visible: dialog.phase === "choose"
        enabled: dialog.canStart
        onTriggered: dialog.begin("ask")
    }
    secondaryActions: [
        Kirigami.Action {
            text: i18nc("@action:button", "Stop")
            visible: dialog.inProgress
            onTriggered: dialog.stop()
        }
    ]
    closePolicy: phase === "starting" || phase === "running" ? QQC2.Popup.NoAutoClose
                                                             : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside

    onDestBucketChanged: destinationChanged()
    onDestPrefixChanged: destinationChanged()
    onDestTypedChanged: destinationChanged()
    onModeChanged: destinationChanged()
    onDestBucketlessChanged: destinationChanged()
    onAboutToHide: {
        ++checkSeq
        ++listSeq
        autoStart = false
        checkTimer.stop()
        listTimer.stop()
        if (conflictDialog.visible)
            conflictDialog.close()
        if (phase === "starting")
            stop()
        else if (phase === "running")
            detach()
    }

    Timer {
        id: checkTimer
        interval: 250
        onTriggered: dialog.check()
    }
    Timer {
        id: listTimer
        interval: 250
        onTriggered: dialog.listFolders()
    }

    Connections {
        target: Backend
        function onNotificationReceived(method, params) {
            if (method !== "copy")
                return
            if (dialog.phase === "starting")
                dialog.early[params.id] = params
            else if (dialog.phase === "running" && params.id === dialog.copyId)
                dialog.applyProgress(params)
        }
        // A crash fails copy.start first (backendCrashed); a stop or restart
        // leaves the ready state first.
        function onStateChanged() {
            if (!Backend.ready && dialog.inProgress)
                dialog.interrupt()
        }
    }

    UploadConflictDialog {
        id: conflictDialog
        objectName: "copyConflictDialog"
        property string target
        property int requestSeq
        onResolved: policy => {
            if (requestSeq === dialog.startSeq && target === JSON.stringify(dialog.input()))
                dialog.begin(policy)
        }
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.Label {
            objectName: "copySummary"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.Wrap
            visible: dialog.phase !== "done" && dialog.phase !== "interrupted"
            text: !dialog.compact ? (dialog.mode === "move" ? i18n("Move %1 from “%2” to:", dialog.selectionText(), dialog.source.bucket + "/" + dialog.source.prefix)
                                                            : i18n("Copy %1 from “%2” to:", dialog.selectionText(), dialog.source.bucket + "/" + dialog.source.prefix))
                  : dialog.mode === "move" ? i18n("Move %1 to “%2”?", dialog.selectionText(), dialog.destLabel)
                  : i18n("Copy %1 to “%2”?", dialog.selectionText(), dialog.destLabel)
        }

        ColumnLayout {
            visible: !dialog.compact && dialog.phase === "choose"
            spacing: Tokens.spacingLarge
            Layout.fillWidth: true

            ColumnLayout {
                visible: dialog.connections.length > 1
                spacing: Tokens.spacingMedium
                Layout.fillWidth: true
                QQC2.Label {
                    text: i18nc("@label:listbox", "Connection")
                    font.weight: Font.Medium
                }
                QQC2.ComboBox {
                    objectName: "destConnectionBox"
                    implicitHeight: Tokens.controlHeightMedium
                    Layout.fillWidth: true
                    model: dialog.connections
                    textRole: "name"
                    currentIndex: dialog.connections.findIndex(c => c.id === dialog.destConnectionId)
                    onActivated: index => {
                        dialog.chooseConnection(dialog.connections[index].id)
                        currentIndex = Qt.binding(() => dialog.connections.findIndex(c => c.id === dialog.destConnectionId))
                    }
                }
            }

            ColumnLayout {
                visible: !dialog.destBucketless
                spacing: Tokens.spacingMedium
                Layout.fillWidth: true
                QQC2.Label {
                    text: i18nc("@label:listbox", "Bucket")
                    font.weight: Font.Medium
                }
                QQC2.ComboBox {
                    objectName: "destBucketBox"
                    implicitHeight: Tokens.controlHeightMedium
                    Layout.fillWidth: true
                    model: dialog.buckets
                    currentIndex: dialog.buckets.indexOf(dialog.destBucket)
                    onActivated: index => {
                        dialog.destBucket = dialog.buckets[index]
                        dialog.destPrefix = ""
                        dialog.destTyped = false
                        currentIndex = Qt.binding(() => dialog.buckets.indexOf(dialog.destBucket))
                    }
                }
            }

            ColumnLayout {
                spacing: Tokens.spacingMedium
                Layout.fillWidth: true
                QQC2.Label {
                    text: i18nc("@label:textbox", "Folder")
                    font.weight: Font.Medium
                }
                QQC2.TextField {
                    objectName: "destPrefixField"
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightLarge
                    font: Tokens.monoFont
                    placeholderText: dialog.destBucketless ? i18n("Root of the connection") : i18n("Bucket root")
                    text: dialog.destPrefix
                    onTextEdited: {
                        dialog.destTyped = true
                        dialog.destPrefix = text
                    }
                }

                // Subfolders of the chosen folder: a click goes into one.
                Rectangle {
                    Layout.fillWidth: true
                    Layout.preferredHeight: Kirigami.Units.gridUnit * 8
                    Kirigami.Theme.colorSet: Kirigami.Theme.View
                    Kirigami.Theme.inherit: false
                    color: Kirigami.Theme.backgroundColor
                    radius: Tokens.radiusSmall
                    border.width: 1
                    border.color: Tokens.frameColor(Kirigami.Theme)

                    QQC2.ScrollView {
                        anchors.fill: parent
                        anchors.margins: 1

                        ListView {
                            objectName: "destFolderList"
                            clip: true
                            model: (dialog.destPrefix !== "" ? [".."] : []).concat(dialog.folders)
                            delegate: QQC2.ItemDelegate {
                                required property var modelData
                                width: ListView.view.width
                                implicitHeight: Tokens.rowHeight
                                icon.name: modelData === ".." ? "go-up" : "folder"
                                text: modelData === ".." ? ".." : modelData.substring(dialog.destPrefix.length).replace(/\/$/, "")
                                // A listed folder is picked; the parent of a typed one stays typed.
                                onClicked: {
                                    if (modelData === "..") {
                                        dialog.destPrefix = dialog.parentOf(dialog.destPrefix)
                                    } else {
                                        dialog.destTyped = false
                                        dialog.destPrefix = modelData
                                    }
                                }
                            }
                            QQC2.BusyIndicator {
                                anchors.centerIn: parent
                                running: dialog.foldersLoading
                                visible: running
                            }
                        }
                    }
                }
            }
        }

        // Shown once copy.check has passed the move: the backend moves only
        // out of a bucket that never had versioning.
        MessageBanner {
            objectName: "moveWarning"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.mode === "move" && dialog.phase === "choose" && !dialog.bucketless
                     && !dialog.checking && dialog.reason === "" && dialog.error === ""
            tone: "warning"
            text: i18n("The moved objects are deleted from “%1” once copied; versioning is not enabled there, so they cannot be restored.", dialog.source.bucket)
        }

        MessageBanner {
            objectName: "acrossNote"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.across && dialog.phase === "choose"
            text: i18n("The objects are downloaded to this computer and uploaded to the other connection: this takes as long as your connection needs for both.")
        }

        MessageBanner {
            objectName: "copyReason"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.reason !== "" && dialog.phase === "choose"
            tone: "warning"
            text: BackendTexts.detail(dialog.reason)
        }

        ColumnLayout {
            visible: dialog.inProgress
            spacing: Tokens.spacing
            Layout.fillWidth: true

            ThinProgress {
                thickness: 8
                Layout.fillWidth: true
                from: 0
                to: dialog.outcome ? Math.max(1, dialog.outcome.total) : 1
                value: dialog.outcome ? dialog.outcome.copied + dialog.outcome.failed : 0
                indeterminate: dialog.phase === "starting"
            }
            QQC2.Label {
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                wrapMode: Text.Wrap
                text: dialog.phase === "starting" ? i18n("Listing the selection…")
                      : dialog.outcome && dialog.outcome.waitingUntil
                      ? i18nc("%1 done of %2 objects, %3 size, %4 time of day", "%1 of %2 objects · %3 · the service asks to wait until %4",
                              dialog.outcome.copied + dialog.outcome.failed, dialog.outcome.total, Format.size(dialog.outcome.bytes),
                              Format.time(dialog.outcome.waitingUntil))
                      : dialog.outcome ? i18nc("%1 done of %2 objects, %3 size", "%1 of %2 objects · %3",
                                               dialog.outcome.copied + dialog.outcome.failed, dialog.outcome.total, Format.size(dialog.outcome.bytes))
                      : ""
            }
        }

        MessageBanner {
            objectName: "copyError"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.error !== ""
            tone: "negative"
            text: dialog.error
        }

        MessageBanner {
            objectName: "copyInterrupted"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.phase === "interrupted"
            tone: "warning"
            text: visible ? dialog.interruptedText(dialog.mode, (dialog.bucketless ? "" : dialog.source.bucket) + "/" + dialog.source.prefix,
                                                   dialog.destLabel, dialog.outcome) : ""
        }

        ColumnLayout {
            visible: dialog.phase === "done" && !!dialog.outcome
            spacing: Tokens.spacingLarge
            Layout.fillWidth: true
            QQC2.Label {
                objectName: "copyResult"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                wrapMode: Text.Wrap
                lineHeight: 1.15
                text: dialog.outcome ? dialog.outcomeText(dialog.outcome) : ""
            }
            MessageBanner {
                visible: !!dialog.outcome && dialog.outcome.errors.length > 0
                tone: "negative"
                showIcon: false
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                Repeater {
                    model: dialog.outcome && dialog.phase === "done" ? dialog.outcome.errors.slice(0, 10) : []
                    delegate: QQC2.Label {
                        required property var modelData
                        text: modelData.key + " — " + BackendTexts.errorText(modelData)
                        font: Tokens.monoFont
                        wrapMode: Text.WrapAnywhere
                        color: Tokens.toneText(Kirigami.Theme, "negative")
                        Layout.fillWidth: true
                        Layout.preferredWidth: 1
                    }
                }
                QQC2.Label {
                    visible: !!dialog.outcome && (dialog.outcome.errors.length > 10 || !!dialog.outcome.errorsTruncated)
                    text: "…"
                    color: Tokens.toneText(Kirigami.Theme, "negative")
                }
            }
        }
    }
}
