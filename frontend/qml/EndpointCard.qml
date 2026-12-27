// SPDX-License-Identifier: Apache-2.0
// "From" / "To" card of the job dialog: a local folder (picker + size) or a
// place in a connection — a bucket, or the root of a connection without
// buckets — (+ optional folder inside it, + the SSE-C key the job reads or
// writes the bucket with).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Dialogs
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format

QQC2.Frame {
    id: card

    property string title
    property var value: ({ type: "local", path: "" })
    // All places: [{connectionId, connectionName, bucket}]; bucket "" is the
    // root of a connection without buckets.
    property var buckets: []
    property bool bucketsLoading: false

    // Filled in for the dialog's texts.
    readonly property bool isLocal: value.type === "local"
    readonly property bool chosen: !isLocal && buckets.some(b => b.connectionId === value.connectionId
                                                                 && b.bucket === (value.bucket || ""))
    readonly property string label: isLocal ? Format.baseName(value.path || "")
                                            : (value.bucket || (chosen ? connectionName(value.connectionId) : ""))
    // Something is chosen; whether it will do is job.validate's answer.
    readonly property bool valid: isLocal ? !!value.path
                                          : !!value.connectionId && (!!value.bucket || chosen)
    property var stat: null // local.stat result
    // job.validate has accepted this side as it is: a folder that does not
    // exist yet is then one the job creates.
    property bool checkedOk: false
    // The job's filters: a local folder counts only the files they select.
    property var filters: null
    property string versioning: "" // bucket.info versioning of the chosen bucket

    // "read" (source) or "write" (destination): the key the card chooses.
    property string keyRole: "read"
    // Saved keys: [{id, name, fingerprint}].
    property var keys: []
    // A job can use customer keys on the chosen bucket (its profile has
    // sseC and syncKeys).
    property bool keysAvailable: false
    // The bucket's default key for keyRole ("" = none), and whether it is set
    // on the bucket itself or comes from the connection.
    property string defaultKeyId: ""
    property bool defaultFromBucket: false
    readonly property string keyId: !isLocal && value.keyId ? value.keyId : ""

    function keyName(id) {
        const k = keys.find(k => k.id === id)
        return k ? k.name : id
    }

    signal edited()

    function update(patch) {
        value = Object.assign({}, value, patch)
        edited()
    }

    function connectionName(id) {
        const i = ConnectionList.indexOf("id", id)
        return i >= 0 ? ConnectionList.get(i).name : ""
    }

    onValueChanged: refresh.restart()
    onFiltersChanged: if (isLocal) refresh.restart()
    Timer {
        id: refresh
        interval: 250
        onTriggered: {
            card.stat = null
            card.versioning = ""
            if (card.isLocal && card.value.path) {
                const params = { path: card.value.path, filters: card.filters || {} }
                const sent = JSON.stringify(params)
                const same = () => JSON.stringify({ path: card.value.path, filters: card.filters || {} }) === sent
                Api.localStat(params, (r, err) => { if (!err && same()) card.stat = r })
            } else if (!card.isLocal && card.value.bucket) {
                const v = card.value
                const same = () => card.value.connectionId === v.connectionId && card.value.bucket === v.bucket
                Api.bucketInfo({ connectionId: v.connectionId, bucket: v.bucket }, (r, err) => {
                    if (!err && same())
                        card.versioning = r.versioning
                })
                Profiles.load(v.connectionId, v.bucket, profile => {
                    if (!same())
                        return
                    card.keysAvailable = Profiles.available(profile, "sseC") && Profiles.available(profile, "syncKeys")
                    // Without keys in jobs nothing of keys is offered; job.validate says
                    // why a bucket that needs one cannot be written.
                    if (!card.keysAvailable) {
                        card.defaultKeyId = ""
                        card.defaultFromBucket = false
                        return
                    }
                    Api.keyDefaults({ connectionId: v.connectionId }, (r, err) => {
                        if (err || !same())
                            return
                        const own = r.items.find(d => d.bucket === v.bucket)
                        const d = own || r.items.find(d => !d.bucket) || {}
                        card.defaultFromBucket = !!own
                        card.defaultKeyId = d.keyId || ""
                        // A bucket chosen just now gets its default key; a saved
                        // job keeps the key it has (keyId "" = chosen: none).
                        if (card.value.keyId === undefined)
                            card.value = Object.assign({}, card.value, { keyId: card.defaultKeyId })
                    })
                })
            }
            if (card.isLocal || !card.value.bucket)
                card.keysAvailable = false
        }
    }

    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false

    padding: Tokens.px(14)
    background: Rectangle {
        color: card.Kirigami.Theme.backgroundColor
        border.color: Tokens.frameColor(card.Kirigami.Theme)
        radius: Tokens.radius
    }

    contentItem: ColumnLayout {
        spacing: Tokens.bannerPaddingV

        SectionLabel {
            text: card.title
            Layout.fillWidth: true
        }

        // Folder | Storage (a bucket, or a folder of a connection without buckets)
        SegmentedControl {
            Layout.fillWidth: true
            variant: "trough"
            currentValue: card.isLocal ? "local" : "connection"
            model: [
                { value: "local", text: i18nc("@option:radio endpoint type", "Folder"), objectName: card.objectName + "Folder" },
                { value: "connection", text: i18nc("@option:radio endpoint type", "Storage"), objectName: card.objectName + "BucketType",
                  enabled: card.buckets.length > 0 || !card.isLocal }
            ]
            onActivated: value => {
                if (value === "local")
                    card.update({ type: "local", path: "", connectionId: undefined, bucket: undefined, prefix: undefined,
                                  prefixTyped: undefined })
                else
                    card.update({ type: "connection", path: undefined,
                                  connectionId: card.buckets.length > 0 ? card.buckets[0].connectionId : "",
                                  bucket: card.buckets.length > 0 ? card.buckets[0].bucket : "", prefix: "" })
            }
        }

        // Both variants stay in a StackLayout: the card is as high as the taller
        // one, so switching Folder/Bucket does not resize the dialog.
        StackLayout {
            Layout.fillWidth: true
            currentIndex: card.isLocal ? 0 : 1
            ColumnLayout {
                spacing: Tokens.bannerPaddingV
                // --- local folder --------------------------------------------------------
                FrameButton {
                    objectName: card.objectName + "Pick"
                    Layout.fillWidth: true
                    implicitHeight: Math.max(Tokens.px(52), implicitContentHeight + topPadding + bottomPadding)
                    leftPadding: Tokens.spacingLarge
                    rightPadding: Tokens.spacingLarge
                    onClicked: folderDialog.open()
                    contentItem: RowLayout {
                        spacing: Tokens.bannerPaddingV
                        Kirigami.Icon {
                            source: "folder"
                            implicitWidth: Kirigami.Units.iconSizes.smallMedium
                            implicitHeight: implicitWidth
                        }
                        ColumnLayout {
                            Layout.fillWidth: true
                            spacing: 1
                            QQC2.Label {
                                text: card.value.path ? card.label : i18n("Choose a folder…")
                                font.weight: card.value.path ? Font.DemiBold : Font.Normal
                                elide: Text.ElideRight
                                Layout.fillWidth: true
                            }
                            HintLabel {
                                visible: !!card.value.path
                                text: card.value.path || ""
                                mono: true
                                wrapMode: Text.NoWrap
                                elide: Text.ElideMiddle
                                Layout.fillWidth: true
                            }
                        }
                        QQC2.Label {
                            visible: !!card.value.path
                            text: i18nc("@action:button change folder", "Change")
                            font: Tokens.smallFont
                            color: Kirigami.Theme.linkColor
                        }
                    }
                }
                // What is in the folder. Problems with it (missing source, a file)
                // are job.validate's, shown by the dialog.
                HintLabel {
                    objectName: card.objectName + "Stat"
                    opacity: text !== "" ? 1 : 0
                    wrapMode: Text.NoWrap
                    elide: Text.ElideRight
                    Layout.fillWidth: true
                    text: !card.stat ? ""
                          : !card.stat.exists ? (card.checkedOk ? i18n("The folder does not exist yet (it is created when files are copied into it).") : "")
                          : !card.stat.isDir ? ""
                          : (card.stat.truncated ? i18np("more than %1 file", "more than %1 files", card.stat.files)
                                                 : i18np("%1 file", "%1 files", card.stat.files)) + " · " + Format.size(card.stat.bytes)
                            + (card.stat.filtered ? " " + i18nc("@info file count", "(after filters)") : "")
                }
                Item { Layout.fillHeight: true }
            }
            ColumnLayout {
                spacing: Tokens.bannerPaddingV
                // --- bucket ---------------------------------------------------------------
                FieldLabel {
                    text: card.value.connectionId && !card.value.bucket ? i18nc("@label:listbox", "Connection")
                                                                        : i18nc("@label:listbox", "Bucket")
                }
                QQC2.ComboBox {
                    id: bucketCombo
                    objectName: card.objectName + "Bucket"
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightLarge
                    model: card.buckets
                    textRole: "bucket"
                    // Set imperatively: ComboBox resets its index when the (async) bucket
                    // list arrives, which would leave a bound index stale.
                    function syncIndex() {
                        currentIndex = card.buckets.findIndex(b => b.connectionId === card.value.connectionId
                                                                   && b.bucket === (card.value.bucket || ""))
                    }
                    // ComboBox selects item 0 itself once a model fills in: re-sync after it.
                    onCountChanged: Qt.callLater(syncIndex)
                    onModelChanged: Qt.callLater(syncIndex)
                    Component.onCompleted: syncIndex()
                    Connections {
                        target: card
                        function onValueChanged() { Qt.callLater(bucketCombo.syncIndex) }
                    }
                    displayText: card.chosen || card.value.bucket ? card.label
                                 : card.bucketsLoading ? i18n("Loading buckets…") : i18n("Choose a bucket")
                    onActivated: index => card.update({ connectionId: card.buckets[index].connectionId, bucket: card.buckets[index].bucket,
                                                        keyId: undefined })
                    delegate: QQC2.ItemDelegate {
                        required property var modelData
                        required property int index
                        width: ListView.view ? ListView.view.width : implicitWidth
                        highlighted: bucketCombo.highlightedIndex === index
                        contentItem: ColumnLayout {
                            spacing: 0
                            SectionLabel {
                                // group header: the connection, shown above its first bucket
                                visible: index === 0 || card.buckets[index - 1].connectionId !== modelData.connectionId
                                text: modelData.connectionName
                                Layout.bottomMargin: Tokens.spacingSmall
                            }
                            QQC2.Label {
                                text: modelData.bucket || i18nc("@item the root of a connection without buckets", "All folders")
                                Layout.leftMargin: Tokens.spacingLarge
                            }
                        }
                    }
                }
                FieldLabel {
                    text: card.value.bucket ? i18nc("@label:textbox", "Folder inside the bucket (optional)")
                                            : i18nc("@label:textbox", "Folder in the connection (optional)")
                }
                QQC2.TextField {
                    objectName: card.objectName + "Prefix"
                    Layout.fillWidth: true
                    implicitHeight: Tokens.controlHeightMedium
                    leftPadding: slash.x + slash.width + Tokens.spacingMedium
                    font: Tokens.monoFont
                    placeholderText: i18nc("@info:placeholder", "e.g. releases/2026")
                    text: card.value.prefix || ""
                    // prefixTyped: the backend reads the path as typed text; one
                    // left as a listing or a saved job gave it is taken as it is.
                    onTextEdited: card.update({ prefix: text, prefixTyped: true })
                    QQC2.Label {
                        id: slash
                        x: Tokens.bannerPaddingV
                        anchors.verticalCenter: parent.verticalCenter
                        text: "/"
                        font: Tokens.monoFont
                        color: Tokens.secondaryText(Kirigami.Theme)
                    }
                }
                // --- encryption key ---------------------------------------------------------
                ColumnLayout {
                    Layout.fillWidth: true
                    visible: !!card.value.bucket && (card.keysAvailable || card.keyId !== "")
                    spacing: Tokens.spacingSmall
                    FieldLabel {
                        text: card.keyRole === "read" ? i18nc("@label:listbox SSE-C key", "Read files with the key")
                                                      : i18nc("@label:listbox SSE-C key", "Encrypt new files with the key")
                    }
                    QQC2.ComboBox {
                        id: keyCombo
                        objectName: card.objectName + "Key"
                        Layout.fillWidth: true
                        implicitHeight: Tokens.controlHeightLarge
                        readonly property var choices: [{ id: "", name: i18nc("@item SSE-C key", "No key"), fingerprint: "" }].concat(card.keys)
                        model: choices
                        textRole: "name"
                        valueRole: "id"
                        // Set imperatively, like the bucket: activating an item would
                        // break a binding.
                        function syncIndex() { currentIndex = Math.max(0, choices.findIndex(k => k.id === card.keyId)) }
                        onModelChanged: Qt.callLater(syncIndex)
                        Component.onCompleted: syncIndex()
                        Connections {
                            target: card
                            function onKeyIdChanged() { Qt.callLater(keyCombo.syncIndex) }
                        }
                        displayText: currentIndex > 0 ? currentText + " · " + Format.fingerprint(choices[currentIndex].fingerprint) : currentText
                        onActivated: index => card.update({ keyId: choices[index].id })
                        delegate: QQC2.ItemDelegate {
                            required property var modelData
                            required property int index
                            width: ListView.view ? ListView.view.width : implicitWidth
                            highlighted: keyCombo.highlightedIndex === index
                            text: modelData.name
                                  + (modelData.fingerprint ? " · " + Format.fingerprint(modelData.fingerprint) : "")
                                  + (modelData.id === card.defaultKeyId ? " — " + i18nc("@item SSE-C key", "bucket default") : "")
                        }
                    }
                }
                HintLabel {
                    objectName: card.objectName + "KeyInfo"
                    visible: !!card.value.bucket && card.keysAvailable
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                    readonly property bool offDefault: card.keyId !== card.defaultKeyId
                    color: offDefault ? Tokens.toneText(Kirigami.Theme, "warning") : Tokens.secondaryText(Kirigami.Theme)
                    text: {
                        let what
                        if (card.keyRole === "read")
                            what = card.keyId !== "" ? i18n("Files are read with the key “%1”.", card.keyName(card.keyId))
                                                     : i18n("Files are read without a key; files encrypted with one stop the job.")
                        else
                            what = card.keyId !== "" ? i18n("New files are encrypted with the key “%1”: only this key opens them.", card.keyName(card.keyId))
                                                     : i18n("Files are written without a customer key.")
                        if (!offDefault)
                            return what
                        const def = card.defaultKeyId !== ""
                                  ? (card.defaultFromBucket ? i18n("The bucket's default key is “%1”.", card.keyName(card.defaultKeyId))
                                                            : i18n("The connection's default key is “%1”.", card.keyName(card.defaultKeyId)))
                                  : i18n("The bucket has no default key.")
                        return what + " " + def
                    }
                }
                HintLabel {
                    objectName: card.objectName + "Info"
                    wrapMode: Text.NoWrap
                    elide: Text.ElideRight
                    Layout.fillWidth: true
                    text: !card.value.bucket && !card.chosen ? "" : card.connectionName(card.value.connectionId)
                          + (card.versioning === "Enabled" ? " · " + i18n("Versioning enabled")
                             : card.versioning === "Suspended" ? " · " + i18n("Versioning suspended") : "")
                }
                Item { Layout.fillHeight: true }
            }
        }

        Item { Layout.fillHeight: true }
    }

    // The caption above a field ("Bucket"); its gap to the field is smaller than between fields.
    component FieldLabel: QQC2.Label {
        font: Tokens.smallFont
        Layout.fillWidth: true
        Layout.bottomMargin: -Tokens.spacingSmall
        elide: Text.ElideRight
    }

    FolderDialog {
        id: folderDialog
        onAccepted: card.update({ path: decodeURIComponent(selectedFolder.toString().replace(/^file:\/\//, "")) })
    }
}
