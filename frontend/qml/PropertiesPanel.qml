// SPDX-License-Identifier: Apache-2.0
// Details of the single selected object (object.head) or folder (object.count).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

QQC2.Pane {
    id: panel

    property string connectionId
    property string bucket
    property var item: null // S3ObjectModel.get(row) or null
    property bool versioned: false
    // The bucket has Object Lock enabled and the provider offers it; the
    // limits are its objectLock params.
    property bool objectLock: false
    property var lockLimits: ({})

    // Saved encryption keys and the bucket's key, for an object that
    // needs a key.
    property var keys: []
    property string bucketKeyId: ""
    readonly property var keyNames: {
        const m = {}
        for (const k of keys)
            m[k.id] = k.name
        return m
    }

    signal downloadRequested()
    signal historyRequested(string key)
    // A key picked here fit: the listing can show it for this object.
    signal encryptionFound(string key, string mode, string keyId)

    property var info: null
    property var usage: null
    property string error: ""
    // The rpc kind of error: a refused access links to the bucket policy.
    property string errorKind: ""
    // The bucket policy can be opened (the provider has policies).
    property bool canOpenPolicy: false
    signal policyRequested()
    property bool loading: false
    property int generation: 0
    // The object needs an SSE-C key that was not found.
    property bool needsKey: false
    property string triedKeyId: ""
    property string keyError: ""
    property bool keyBusy: false
    property bool holdBusy: false
    // The key that fit here, used for the download as well.
    property string chosenKeyId: ""

    padding: Tokens.pageMargin
    clip: true
    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false
    background: Rectangle { color: Tokens.subtleBackground(Kirigami.Theme) }

    onItemChanged: refresh()
    onConnectionIdChanged: refresh()
    onBucketChanged: refresh()

    function refresh() {
        info = null
        usage = null
        error = ""
        errorKind = ""
        needsKey = false
        keyBusy = false
        holdBusy = false
        triedKeyId = ""
        keyError = ""
        chosenKeyId = ""
        const gen = ++generation
        if (!item || !connectionId) {
            loading = false
            return
        }
        loading = true
        if (item.isFolder) {
            loading = false // folder size is computed on demand
            return
        }
        Api.objectHead({ connectionId: connectionId, bucket: bucket, key: item.key }, (result, err) => {
            if (gen !== generation)
                return
            loading = false
            if (!err) {
                info = result
            } else if (err.kind === "keyRequired" || err.kind === "keyMismatch") {
                // The key card below explains it and lets the user pick a key.
                needsKey = true
                triedKeyId = err.kind === "keyMismatch" ? panel.bucketKeyId : ""
            } else {
                panel.fail(err)
            }
        })
    }

    function fail(err) {
        error = BackendTexts.errorText(err)
        errorKind = err.kind || ""
    }

    // Reads the object with a key the user picked.
    function verify(keyId, remember) {
        const gen = generation
        const forKey = item.key
        keyBusy = true
        Api.encryptionVerify({ connectionId: connectionId, bucket: bucket, key: forKey,
                                            keyId: keyId, remember: remember }, (r, err) => {
            if (gen !== generation)
                return
            keyBusy = false
            if (err) {
                keyError = err.kind === "keyMismatch"
                    ? i18n("The key “%1” does not fit this object either.", keyNames[keyId] || "")
                    : err.message
                return
            }
            keyError = ""
            chosenKeyId = keyId
            loadWith(keyId)
        })
    }

    // Shows the properties read with a key that fit.
    function loadWith(keyId) {
        const gen = ++generation
        loading = true
        Api.objectHead({ connectionId: connectionId, bucket: bucket, key: item.key, keyId: keyId }, (result, err) => {
            if (gen !== generation)
                return
            loading = false
            if (err) {
                panel.fail(err)
                return
            }
            needsKey = false
            info = result
            panel.encryptionFound(result.key, result.encryption.mode, result.encryption.keyId || "")
        })
    }

    function computeUsage() {
        const gen = generation
        loading = true
        Api.objectCount({ connectionId: connectionId, bucket: bucket, prefix: item.key }, (result, err) => {
            if (gen !== generation)
                return
            loading = false
            if (err)
                panel.fail(err)
            else
                usage = result
        })
    }

    Kirigami.PlaceholderMessage {
        anchors.centerIn: parent
        width: parent.width - Kirigami.Units.gridUnit * 2
        visible: !panel.item
        icon.name: "documentinfo"
        text: i18n("No selection")
        explanation: i18n("Select one object to see its properties.")
    }

    ColumnLayout {
        anchors.fill: parent
        visible: !!panel.item
        spacing: Tokens.px(14)

        ColumnLayout {
            spacing: Tokens.spacingSmall
            Layout.fillWidth: true
            SectionLabel {
                text: panel.item && panel.item.isFolder ? i18nc("@title", "Folder") : i18nc("@title", "Object")
            }
            QQC2.Label {
                objectName: "propertiesTitle"
                text: panel.item ? Format.baseName(panel.item.key) : ""
                font: Tokens.panelTitleFont
                wrapMode: Text.WrapAnywhere
                Layout.fillWidth: true
                Accessible.role: Accessible.Heading
            }
        }

        MessageBanner {
            objectName: "propertiesError"
            Layout.fillWidth: true
            visible: panel.error !== ""
            tone: "negative"
            text: panel.error
            Kirigami.LinkButton {
                objectName: "openPolicy"
                visible: panel.errorKind === "accessDenied" && panel.canOpenPolicy
                text: i18nc("@action:button", "Open Bucket Policy")
                onClicked: panel.policyRequested()
            }
        }

        KeyPickCard {
            objectName: "objectKeyCard"
            Layout.fillWidth: true
            visible: panel.needsKey
            subject: "object"
            keys: panel.keys
            triedKeyName: panel.keyNames[panel.triedKeyId] || ""
            busy: panel.keyBusy
            error: panel.keyError
            onVerify: (keyId, remember) => panel.verify(keyId, remember)
        }

        QQC2.BusyIndicator {
            visible: panel.loading
            running: visible
            Layout.alignment: Qt.AlignHCenter
        }

        // Object metadata (PropertyGrid's look; the encryption row is a chip)
        GridLayout {
            visible: !!panel.info
            columns: 2
            columnSpacing: Tokens.spacingLarge
            rowSpacing: Tokens.spacingMedium
            Layout.fillWidth: true

            component Key: QQC2.Label {
                font: Tokens.smallFont
                color: Tokens.secondaryText(Kirigami.Theme)
                Layout.alignment: Qt.AlignTop | Qt.AlignLeft
            }
            component Value: QQC2.Label {
                Layout.fillWidth: true
                font: Tokens.smallFont
                wrapMode: Text.WrapAnywhere
                textFormat: Text.PlainText
            }

            Key { text: i18n("Size") }
            Value { text: panel.info ? Format.size(panel.info.size) + " (" + Number(panel.info.size).toLocaleString(Qt.locale(), "f", 0) + " B)" : "" }
            Key { text: i18n("Modified") }
            Value { text: panel.info ? Format.dateTime(new Date(panel.info.lastModified)) : "" }
            Key { text: i18n("Type") }
            Value { text: panel.info ? (panel.info.contentType || "—") : "" }
            Key { text: i18n("Class") }
            Value { text: panel.info ? panel.info.storageClass : "" }
            Key { text: i18n("Encryption"); Layout.alignment: Qt.AlignVCenter | Qt.AlignLeft }
            EncryptionChip {
                objectName: "encryption"
                Layout.fillWidth: true
                mode: panel.info ? panel.info.encryption.mode : ""
                keyName: panel.info ? (panel.keyNames[panel.info.encryption.keyId] || "") : ""
            }
            Key { text: "ETag" }
            Value { text: panel.info ? panel.info.etag : ""; font: Tokens.monoFont }
            Key { text: i18n("Version ID"); visible: !!(panel.info && panel.info.versionId) }
            Value { text: panel.info && panel.info.versionId ? panel.info.versionId : ""; font: Tokens.monoFont; visible: !!(panel.info && panel.info.versionId) }
        }

        // Object Lock: what holds the object, and its controls in lock-enabled buckets.
        MessageBanner {
            objectName: "lockInfo"
            Layout.fillWidth: true
            readonly property bool held: !!(panel.info && (panel.info.lockMode || panel.info.legalHold))
            visible: held || (panel.objectLock && !!panel.info)
            tone: "warning"
            iconName: "object-locked"
            text: !panel.info ? ""
                  : (panel.info.lockMode ? i18n("Object Lock · %1 until %2.", panel.info.lockMode, Format.dateTime(new Date(panel.info.retainUntil))) : "")
                    + (panel.info.legalHold ? (panel.info.lockMode ? " " : "") + i18n("Legal hold is on. The object cannot be deleted.") : "")

            QQC2.Button {
                objectName: "editRetention"
                visible: panel.objectLock && !!panel.info
                implicitHeight: Tokens.controlHeightSmall
                text: i18nc("@action:button", "Retention…")
                icon.name: "object-locked"
                onClicked: {
                    retentionDialog.connectionId = panel.connectionId
                    retentionDialog.bucket = panel.bucket
                    retentionDialog.limits = panel.lockLimits
                    retentionDialog.edit(panel.info)
                }
            }
            QQC2.CheckBox {
                objectName: "legalHold"
                visible: panel.objectLock && !!panel.info
                text: i18nc("@option:check", "Legal hold")
                checked: !!(panel.info && panel.info.legalHold)
                enabled: !panel.holdBusy
                onToggled: {
                    const gen = panel.generation
                    panel.holdBusy = true
                    Api.objectSetLegalHold({ connectionId: panel.connectionId, bucket: panel.bucket,
                                             key: panel.info.key, versionId: panel.info.versionId || "", on: checked }, (r, err) => {
                        if (gen !== panel.generation)
                            return
                        panel.refresh()
                        if (err)
                            panel.fail(err)
                    })
                }
            }
        }

        // User metadata
        ColumnLayout {
            visible: !!(panel.info && Object.keys(panel.info.metadata).length > 0)
            spacing: Tokens.spacingSmall
            Layout.fillWidth: true
            SectionLabel {
                text: i18n("Metadata")
            }
            Repeater {
                model: panel.info ? Object.keys(panel.info.metadata) : []
                delegate: QQC2.Label {
                    required property string modelData
                    text: modelData + ": " + panel.info.metadata[modelData]
                    font: Tokens.monoFont
                    wrapMode: Text.WrapAnywhere
                    Layout.fillWidth: true
                }
            }
        }

        // Folder usage
        ColumnLayout {
            visible: !!(panel.item && panel.item.isFolder)
            spacing: Tokens.spacingLarge
            Layout.fillWidth: true
            QQC2.Label {
                visible: !!panel.usage
                text: panel.usage ? i18np("%1 object", "%1 objects", panel.usage.objects) + " · " + Format.size(panel.usage.bytes) : ""
                font.weight: Font.DemiBold
                font.features: { "tnum": 1 }
            }
            QQC2.Button {
                visible: !panel.usage && !panel.loading
                implicitHeight: Tokens.controlHeightMedium
                text: i18nc("@action:button", "Calculate Size")
                icon.name: "view-statistics"
                onClicked: panel.computeUsage()
            }
        }

        // Latest versions (versioned buckets)
        ColumnLayout {
            id: versionsBox
            visible: panel.versioned && !!panel.item && !panel.item.isFolder
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            S3VersionModel {
                id: recent
                pageSize: 4
                connectionId: versionsBox.visible ? panel.connectionId : ""
                bucket: panel.bucket
                key: versionsBox.visible ? panel.item.key : ""
            }

            SectionLabel {
                text: recent.hasMore ? i18n("Versions · %1+", recent.count) : i18n("Versions · %1", recent.count)
            }
            Repeater {
                model: recent
                delegate: RowLayout {
                    required property int index
                    required property bool isLatest
                    required property bool isDeleteMarker
                    required property var lastModified
                    required property var size
                    visible: index < 3
                    spacing: Tokens.spacing
                    Layout.fillWidth: true
                    StatusDot {
                        tone: isDeleteMarker ? "negative" : isLatest ? "positive" : "neutral"
                    }
                    QQC2.Label {
                        text: Format.dateTime(lastModified) + (isLatest ? " · " + i18n("current") : "")
                        font: Tokens.smallFont
                        elide: Text.ElideRight
                        Layout.fillWidth: true
                    }
                    QQC2.Label {
                        text: isDeleteMarker ? "—" : Format.size(size)
                        font: Tokens.smallFont
                        color: Tokens.secondaryText(Kirigami.Theme)
                    }
                }
            }
            Kirigami.LinkButton {
                objectName: "openHistory"
                text: i18nc("@action:button", "Version History")
                font: Tokens.smallFont
                onClicked: panel.historyRequested(panel.item.key)
            }
        }

        Item { Layout.fillHeight: true }

        QQC2.Button {
            visible: !!(panel.item && !panel.item.isFolder)
            Layout.fillWidth: true
            implicitHeight: Tokens.controlHeightMedium
            text: i18nc("@action:button", "Download…")
            icon.name: "cloud-download"
            onClicked: panel.downloadRequested()
        }
    }

    RetentionDialog {
        id: retentionDialog
        objectName: "selectionRetention"
        onSaved: panel.refresh()
    }
}
