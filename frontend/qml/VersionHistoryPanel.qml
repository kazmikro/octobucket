// SPDX-License-Identifier: Apache-2.0
// Timeline of one key's versions: restore (remove delete markers), make an
// old version current, download a version, delete a version permanently.
// Each version shows how it is encrypted; one that needs another SSE-C key
// than the bucket's lets the user pick it. In a bucket with Object Lock each
// version also shows what keeps it from being deleted.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Dialogs
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

QQC2.Pane {
    id: panel

    property string connectionId
    property string bucket
    property string key
    // Why the bucket takes no writes now ("" = it does): restoring and
    // making a version current write, and are not offered then.
    property string writesRefused: ""
    property bool objectLock: false

    // Something changed in the bucket (other views should reload).
    signal changed()

    property string error: ""
    // The rpc kind of error: a refused access links to the bucket policy.
    property string errorKind: ""
    property bool canOpenPolicy: false
    signal policyRequested()
    // What an operation did instead of what was asked (a restore that found
    // nothing to restore).
    property string notice: ""
    property string busyVersion: ""
    // Version refused by GOVERNANCE retention: offers a bypass delete.
    property string governanceVersion: ""

    // Saved encryption keys, for choosing the key of a version.
    property var keys: []
    readonly property var keyNames: {
        const m = {}
        for (const k of keys)
            m[k.id] = k.name
        return m
    }
    // What checks made here found: versionId → {mode, keyId}. Versions the
    // backend already knew come with the listing.
    property var found: ({})
    // Keys that fit a version but were not remembered: versionId → keyId.
    property var chosenKeys: ({})
    // versionId → message of a key that was tried here and did not fit.
    property var keyErrors: ({})
    property var checkQueue: []
    // versionId → object.getRetention answer, null while it is read, or
    // {error} when it could not be.
    property var retention: ({})
    // Drops answers asked for before the target changed or a reload.
    property int retentionGeneration: 0
    // The newest versions are checked unasked; older ones on request.
    readonly property int autoCheckRows: 10

    topPadding: Tokens.pageMargin
    bottomPadding: Tokens.pageMargin
    leftPadding: Tokens.dialogPaddingH
    rightPadding: Tokens.dialogPaddingH
    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false
    background: Rectangle {
        color: Tokens.subtleBackground(Kirigami.Theme)
        Kirigami.Separator {
            anchors { left: parent.left; top: parent.top; bottom: parent.bottom }
        }
    }

    property int generation: 0
    onKeyChanged: resetTarget()
    onConnectionIdChanged: resetTarget()
    onBucketChanged: resetTarget()
    function resetTarget() {
        ++generation
        governanceVersion = ""
        busyVersion = ""
        if (confirmDelete && confirmDelete.opened)
            confirmDelete.close()
        if (confirmBypass && confirmBypass.opened)
            confirmBypass.close()
        error = ""
        errorKind = ""
        notice = ""
        found = {}
        chosenKeys = {}
        keyErrors = {}
        checkQueue = []
        forgetRetention()
    }
    onObjectLockChanged: forgetRetention()
    function forgetRetention() {
        ++retentionGeneration
        retention = {}
    }

    function loadRetention(versionId) {
        if (!objectLock || versionId === "" || retention[versionId] !== undefined)
            return
        const gen = retentionGeneration
        retention = Object.assign({}, retention, { [versionId]: null })
        Api.objectGetRetention({ connectionId: connectionId, bucket: bucket, key: key, versionId: versionId }, (r, err) => {
            if (gen !== retentionGeneration)
                return
            retention = Object.assign({}, retention, { [versionId]: err ? { error: BackendTexts.errorText(err), kind: err.kind || "" } : r })
        })
    }
    Component.onCompleted: loadKeys()

    function loadKeys() {
        Api.keyList({}, (r, err) => {
            if (!err)
                keys = r.items
        })
    }

    function encryptionOf(versionId, listedMode, listedKeyId) {
        return found[versionId] || { mode: listedMode, keyId: listedKeyId }
    }

    function setFound(versionId, encryption) {
        const f = Object.assign({}, found)
        f[versionId] = encryption
        found = f
    }

    // Queues a check; versions asked for in one go share a request.
    function check(versionId) {
        if (checkQueue.indexOf(versionId) < 0) {
            checkQueue = checkQueue.concat([versionId])
            checkTimer.restart()
        }
    }

    function runChecks() {
        const versions = checkQueue
        checkQueue = []
        if (versions.length === 0 || key === "")
            return
        const gen = generation
        const forKey = key
        Api.encryptionCheck({ connectionId: connectionId, bucket: bucket,
                                           objects: versions.map(v => ({ key: forKey, versionId: v })) }, (r, err) => {
            if (err || gen !== generation)
                return
            const f = Object.assign({}, found)
            for (const it of r.items) {
                if (it.encryption)
                    f[it.versionId] = it.encryption
            }
            found = f
        })
    }

    // Reads a version with a key the user picked.
    function verify(versionId, keyId, remember) {
        const gen = generation
        busyVersion = versionId
        Api.encryptionVerify({ connectionId: connectionId, bucket: bucket, key: key,
                                            versionId: versionId, keyId: keyId, remember: remember }, (r, err) => {
            if (gen !== generation)
                return
            busyVersion = ""
            const e = Object.assign({}, keyErrors)
            if (err) {
                e[versionId] = err.kind === "keyMismatch"
                    ? i18n("The key “%1” does not fit this version either.", keyNames[keyId] || "")
                    : err.message
                keyErrors = e
                return
            }
            delete e[versionId]
            keyErrors = e
            const c = Object.assign({}, chosenKeys)
            c[versionId] = keyId
            chosenKeys = c
            setFound(versionId, r.encryption)
        })
    }

    Timer {
        id: checkTimer
        interval: 50
        onTriggered: panel.runChecks()
    }

    S3VersionModel {
        id: history
        objectName: "historyModel"
        connectionId: panel.key !== "" ? panel.connectionId : ""
        bucket: panel.bucket
        key: panel.key
    }

    function done(err) {
        busyVersion = ""
        notice = ""
        if (err) {
            error = BackendTexts.errorText(err)
            errorKind = err.kind || ""
            return
        }
        error = ""
        forgetRetention()
        history.reload()
        panel.changed()
    }

    function restore() {
        const gen = generation
        busyVersion = "restore"
        Api.objectRestore({ connectionId: connectionId, bucket: bucket, keys: [key] }, (r, err) => {
            if (gen !== generation)
                return
            if (!err && r.errors.length > 0)
                err = { kind: r.errors[0].kind, message: r.errors[0].message }
            done(err)
            if (err)
                return
            if (r.skipped.length > 0)
                notice = BackendTexts.detail(r.skipped[0].reason) || i18n("The object was not restored.")
            else
                applicationWindow().showPassiveNotification(i18n("“%1” restored", Format.baseName(key)))
        })
    }

    function promote(versionId) {
        const gen = generation
        busyVersion = versionId
        const params = { connectionId: connectionId, bucket: bucket, key: key, versionId: versionId }
        if (chosenKeys[versionId])
            params.keyId = chosenKeys[versionId]
        Api.objectPromoteVersion(params, (r, err) => {
            if (gen !== generation)
                return
            done(err)
            if (!err)
                applicationWindow().showPassiveNotification(i18n("The selected version is current again"))
        })
    }

    function deleteVersion(versionId) {
        const gen = generation
        busyVersion = versionId
        governanceVersion = ""
        Api.objectDeleteVersion({ connectionId: connectionId, bucket: bucket, key: key, versionId: versionId }, (r, err) => {
            if (gen !== generation)
                return
            if (err && err.kind === "locked" && err.detail === "governanceRetention")
                governanceVersion = versionId
            done(err)
        })
    }

    function deleteBypass(versionId) {
        const gen = generation
        busyVersion = versionId
        Api.objectDeleteVersionBypass({ connectionId: connectionId, bucket: bucket, key: key, versionId: versionId }, (r, err) => {
            if (gen !== generation)
                return
            if (!err)
                governanceVersion = ""
            done(err)
        })
    }

    Kirigami.PlaceholderMessage {
        anchors.centerIn: parent
        width: parent.width - Kirigami.Units.gridUnit * 2
        visible: panel.key === ""
        icon.name: "view-history"
        text: i18n("No object selected")
        explanation: i18n("Select an object to see its version history.")
    }

    ColumnLayout {
        anchors.fill: parent
        visible: panel.key !== ""
        spacing: Tokens.spacingLarge

        ColumnLayout {
            spacing: Tokens.spacingTiny
            Layout.fillWidth: true
            SectionLabel { text: i18nc("@title", "Versions and keys") }
            QQC2.Label {
                objectName: "historyTitle"
                text: panel.key
                font: Qt.font({ family: Tokens.monoFont.family, pointSize: Tokens.pointSize(15), weight: Font.DemiBold })
                wrapMode: Text.WrapAnywhere
                Layout.fillWidth: true
            }
        }

        MessageBanner {
            id: errorBanner
            visible: panel.error !== "" || history.errorString !== ""
            tone: "negative"
            text: panel.error || history.errorString
            Layout.fillWidth: true
            onVisibleChanged: if (!visible) panel.error = ""
            showCloseButton: panel.error !== ""
            onCloseRequested: panel.error = ""

            Kirigami.LinkButton {
                visible: panel.canOpenPolicy && panel.error !== "" && panel.errorKind === "accessDenied"
                text: i18nc("@action:button", "Open Bucket Policy")
                onClicked: panel.policyRequested()
            }
            QQC2.Button {
                visible: panel.governanceVersion !== ""
                text: i18nc("@action:button", "Delete with Governance Bypass…")
                icon.name: "object-unlocked"
                implicitHeight: Tokens.controlHeightSmall
                onClicked: confirmBypass.open()
            }
        }

        MessageBanner {
            objectName: "historyNotice"
            visible: panel.notice !== ""
            tone: "warning"
            text: panel.notice
            Layout.fillWidth: true
            showCloseButton: true
            onCloseRequested: panel.notice = ""
        }

        QQC2.ScrollView {
            Layout.fillWidth: true
            Layout.fillHeight: true

            ListView {
                id: timeline
                objectName: "historyList"
                model: history
                clip: true
                onAtYEndChanged: if (atYEnd && history.hasMore && !history.loading) history.loadMore()

                delegate: TimelineItem {
                    id: entry
                    required property int index
                    required property string versionId
                    required property bool isLatest
                    required property bool isDeleteMarker
                    required property var size
                    required property var lastModified
                    required property string encryption
                    required property string encryptionKeyId
                    // Restore applies when the newest entry is a delete marker.
                    readonly property bool restorable: index === 0 && isDeleteMarker
                    readonly property var enc: panel.encryptionOf(versionId, encryption, encryptionKeyId)
                    readonly property bool needsKey: enc.mode === "sseCNoKey" || enc.mode === "sseCKeyMismatch"

                    readonly property var lock: panel.retention[versionId]

                    Component.onCompleted: {
                        if (!isDeleteMarker && enc.mode === "" && index < panel.autoCheckRows)
                            panel.check(versionId)
                        if (!isDeleteMarker)
                            panel.loadRetention(versionId)
                    }

                    width: ListView.view.width
                    tone: isDeleteMarker ? "negative" : isLatest ? "positive" : "neutral"
                    hollow: isDeleteMarker
                    last: index === timeline.count - 1

                    Flow {
                        Layout.fillWidth: true
                        spacing: Tokens.spacing
                        Badge {
                            visible: entry.isDeleteMarker || entry.isLatest
                            text: entry.isDeleteMarker
                                  ? (entry.isLatest ? i18n("Delete marker · current") : i18n("Delete marker"))
                                  : i18n("Current")
                            tone: entry.isDeleteMarker ? "negative" : "positive"
                        }
                        QQC2.Label {
                            text: Format.dateTime(entry.lastModified)
                            font: entry.isDeleteMarker ? Tokens.smallFont
                                                       : Qt.font({ family: Tokens.defaultFont.family, pointSize: Tokens.defaultFont.pointSize, weight: Font.DemiBold })
                            color: entry.isDeleteMarker ? Tokens.secondaryText(Kirigami.Theme) : Kirigami.Theme.textColor
                        }
                        HintLabel {
                            visible: !entry.isDeleteMarker
                            text: Format.size(entry.size)
                        }
                    }
                    HintLabel {
                        text: "v: " + entry.versionId
                        font: Tokens.monoSmallFont
                        wrapMode: Text.NoWrap
                        elide: Text.ElideMiddle
                        Layout.fillWidth: true
                    }

                    // Encryption of the version
                    RowLayout {
                        visible: !entry.isDeleteMarker && !entry.needsKey
                        spacing: Tokens.spacing
                        EncryptionChip {
                            objectName: "versionEncryption"
                            mode: entry.enc.mode
                            keyName: panel.keyNames[entry.enc.keyId] || ""
                            pending: panel.checkQueue.indexOf(entry.versionId) >= 0
                        }
                        Kirigami.LinkButton {
                            visible: entry.enc.mode === "" && panel.checkQueue.indexOf(entry.versionId) < 0
                            text: i18nc("@action:button", "Check")
                            font: Tokens.smallFont
                            onClicked: panel.check(entry.versionId)
                        }
                    }

                    // What keeps the version from being deleted
                    RowLayout {
                        objectName: "versionLock"
                        visible: panel.objectLock && !entry.isDeleteMarker
                        Layout.fillWidth: true
                        spacing: Tokens.spacingSmall
                        readonly property bool blocked: !!entry.lock && !!entry.lock.deleteBlocked
                        Kirigami.Icon {
                            source: parent.blocked ? "object-locked" : "object-unlocked"
                            color: parent.blocked ? Kirigami.Theme.negativeTextColor : Tokens.secondaryText(Kirigami.Theme)
                            isMask: true
                            Layout.alignment: Qt.AlignTop
                            implicitWidth: Tokens.iconSize
                            implicitHeight: implicitWidth
                        }
                        ColumnLayout {
                            Layout.fillWidth: true
                            spacing: 0
                            QQC2.Label {
                                objectName: "versionLockText"
                                text: entry.lock === undefined || entry.lock === null ? i18n("Reading the protection…")
                                    : entry.lock.error ? i18n("The protection could not be read: %1", entry.lock.error)
                                    : BackendTexts.versionLock(entry.lock.deleteBlocked || "",
                                                               entry.lock.retainUntil ? Format.dateTime(new Date(entry.lock.retainUntil)) : "")
                                font: Tokens.smallFont
                                color: !!entry.lock && (!!entry.lock.deleteBlocked || !!entry.lock.error)
                                       ? Kirigami.Theme.negativeTextColor : Tokens.secondaryText(Kirigami.Theme)
                                wrapMode: Text.Wrap
                                Layout.fillWidth: true
                            }
                            Kirigami.LinkButton {
                                objectName: "versionLockPolicy"
                                visible: panel.canOpenPolicy && !!entry.lock && entry.lock.kind === "accessDenied"
                                text: i18nc("@action:button", "Open Bucket Policy")
                                font: Tokens.smallFont
                                onClicked: panel.policyRequested()
                            }
                        }
                    }

                    // A version under a key the chain did not find
                    KeyPickCard {
                        objectName: "needsKeyCard"
                        visible: !entry.isDeleteMarker && entry.needsKey
                        Layout.fillWidth: true
                        keys: panel.keys
                        triedKeyName: entry.enc.mode === "sseCKeyMismatch" ? (panel.keyNames[entry.enc.keyId] || "") : ""
                        busy: panel.busyVersion !== ""
                        error: panel.keyErrors[entry.versionId] || ""
                        onVerify: (keyId, remember) => panel.verify(entry.versionId, keyId, remember)
                    }

                    Flow {
                        Layout.fillWidth: true
                        Layout.topMargin: Tokens.spacingTiny
                        spacing: Tokens.spacingLarge
                        enabled: panel.busyVersion === ""

                        AccentButton {
                            visible: entry.restorable
                            objectName: "restoreButton"
                            text: i18nc("@action:button", "Restore Object")
                            icon.name: "edit-undo"
                            implicitHeight: Tokens.controlHeightSmall
                            enabled: panel.writesRefused === ""
                            QQC2.ToolTip.text: panel.writesRefused
                            QQC2.ToolTip.visible: hovered && panel.writesRefused !== ""
                            onClicked: panel.restore()
                        }
                        Kirigami.LinkButton {
                            objectName: "promoteButton"
                            visible: !entry.isDeleteMarker && !entry.isLatest
                            text: i18nc("@action:button", "Make Current")
                            font: Tokens.smallFont
                            enabled: panel.writesRefused === ""
                            QQC2.ToolTip.text: panel.writesRefused
                            QQC2.ToolTip.visible: mouseArea.containsMouse && panel.writesRefused !== ""
                            onClicked: panel.promote(entry.versionId)
                        }
                        Kirigami.LinkButton {
                            visible: !entry.isDeleteMarker
                            text: i18nc("@action:button", "Download…")
                            font: Tokens.smallFont
                            onClicked: {
                                downloadDialog.target = { connectionId: panel.connectionId, bucket: panel.bucket,
                                                          key: panel.key, versionId: entry.versionId,
                                                          keyId: panel.chosenKeys[entry.versionId] || "" }
                                downloadDialog.open()
                            }
                        }
                        QQC2.AbstractButton {
                            text: entry.isDeleteMarker ? i18nc("@action:button", "Remove Marker…") : i18nc("@action:button", "Delete Permanently…")
                            padding: 0
                            hoverEnabled: true
                            contentItem: QQC2.Label {
                                text: parent.text
                                font: Tokens.smallFont
                                color: Kirigami.Theme.negativeTextColor
                                textFormat: Text.PlainText
                            }
                            background: Rectangle {
                                color: "transparent"
                                border.width: parent.visualFocus ? 1 : 0
                                border.color: Kirigami.Theme.focusColor
                            }
                            HoverHandler { cursorShape: Qt.PointingHandCursor }
                            onClicked: {
                                confirmBypass.close()
                                confirmDelete.versionId = entry.versionId
                                confirmDelete.marker = entry.isDeleteMarker
                                confirmDelete.when = Format.dateTime(entry.lastModified)
                                confirmDelete.open()
                            }
                        }
                        QQC2.BusyIndicator {
                            visible: panel.busyVersion === entry.versionId || (entry.restorable && panel.busyVersion === "restore")
                            running: visible
                            implicitHeight: Kirigami.Units.gridUnit * 1.5
                        }
                    }
                }

                QQC2.BusyIndicator {
                    anchors.centerIn: parent
                    running: timeline.count === 0 && history.loading
                    visible: running
                }
            }
        }

        DangerConfirmInline {
            id: confirmDelete
            objectName: "confirmDeleteVersion"
            property string versionId
            property bool marker: false
            property string when
            title: marker ? i18nc("@title:dialog", "Remove Delete Marker") : i18nc("@title:dialog", "Delete Version Permanently")
            message: marker
                     ? i18n("Remove the delete marker of %1? If it is the newest entry, the previous version becomes current again.", when)
                     : i18n("Delete the version of %1 permanently? Its data is removed from the bucket. This cannot be undone.", when)
            confirmText: marker ? "" : panel.key
            actionText: marker ? i18nc("@action:button", "Remove Marker") : i18nc("@action:button", "Delete Version")
            property int targetGeneration: -1
            Layout.fillWidth: true
            onAboutToShow: targetGeneration = panel.generation
            onConfirmed: if (targetGeneration === panel.generation) panel.deleteVersion(versionId)
        }

        DangerConfirmInline {
            id: confirmBypass
            objectName: "confirmBypass"
            title: i18nc("@title:dialog", "Bypass Governance Retention")
            message: i18n("This version is protected by GOVERNANCE retention. Deleting it anyway needs the BypassGovernanceRetention permission and removes the data permanently. Type the key to confirm.")
            confirmText: panel.key
            actionText: i18nc("@action:button", "Delete Anyway")
            property int targetGeneration: -1
            property string versionId
            Layout.fillWidth: true
            onAboutToShow: {
                confirmDelete.close()
                targetGeneration = panel.generation
                versionId = panel.governanceVersion
            }
            onConfirmed: if (targetGeneration === panel.generation && versionId !== "") panel.deleteBypass(versionId)
        }
    }

    FolderDialog {
        id: downloadDialog
        property var target: ({})
        title: i18nc("@title:window", "Download Version To")
        onAccepted: Transfers.downloadVersions(target.connectionId, target.bucket,
                                               [{ key: target.key, versionId: target.versionId, keyId: target.keyId }], selectedFolder)
    }
}
