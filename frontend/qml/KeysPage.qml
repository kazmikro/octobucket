// SPDX-License-Identifier: Apache-2.0
// The vault of SSE-C keys: the list, and for the selected key its
// fingerprint and the places where it is a default. Which bucket uses which
// key is set in the bucket settings.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

Kirigami.Page {
    id: page
    objectName: "keysPage"

    property var keys: []
    property var connectionNames: ({})
    property bool loading: false
    property string error: ""
    property string filter: ""
    property string selectedId: ""

    readonly property var shown: {
        const f = filter.trim().toLowerCase().replace(/\s+/g, "")
        if (f === "")
            return keys
        return keys.filter(k => k.name.toLowerCase().replace(/\s+/g, "").indexOf(f) >= 0 || k.fingerprint.indexOf(f) >= 0)
    }
    readonly property var selected: keys.find(k => k.id === selectedId) || null

    title: i18nc("@title", "Encryption Keys")
    padding: 0
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None
    Kirigami.Theme.colorSet: Kirigami.Theme.Window
    Kirigami.Theme.inherit: false

    background: Rectangle { color: Kirigami.Theme.backgroundColor }

    header: PageHeader {
        title: page.title
        detail: i18np("SSE-C · %1 key · kept in the system keyring", "SSE-C · %1 keys · kept in the system keyring", page.keys.length)

        AccentButton {
            objectName: "importKeyAction"
            text: i18nc("@action:button", "Import Key…")
            icon.name: "document-import"
            implicitHeight: Tokens.controlHeight
            onClicked: importDialog.open()
        }
    }

    Component.onCompleted: load()

    function load() {
        reload("")
    }

    // message: an error of the action that asked for the reload, shown after it.
    function reload(message) {
        loading = true
        Api.keyList({}, (r, err) => {
            loading = false
            error = err ? err.message : message
            keys = err ? [] : r.items
            if (!selected)
                selectedId = keys.length > 0 ? keys[0].id : ""
        })
        Api.connectionList({}, (r, err) => {
            if (err)
                return
            const names = {}
            for (const c of r.items)
                names[c.id] = c.name
            connectionNames = names
        })
    }

    function rename(id, name) {
        Api.keyRename({ id: id, name: name }, (r, err) => {
            error = err ? err.message : ""
            load()
        })
    }

    function remove(id, objects, places) {
        Api.keyDelete({ id: id, confirmObjects: objects, confirmPlaces: places }, (r, err) => {
            reload(err ? BackendTexts.errorText(err) : "")
        })
    }

    function usageText(key) {
        if (key.uses.length === 0)
            return i18nc("@info a key that is no default anywhere", "Not assigned")
        const first = useTarget(key.uses[0])
        return key.uses.length === 1 ? first : i18ncp("%2 a connection or bucket", "%2 and %1 more", "%2 and %1 more", key.uses.length - 1, first)
    }

    function objectsText(key) {
        if (key.knownObjects > 0)
            return i18ncp("@info", "%1 known object", "%1 known objects", key.knownObjects)
        if (key.places.length > 0)
            return i18ncp("@info a key that encrypted objects there", "Used in %1 bucket", "Used in %1 buckets", key.places.length)
        return i18nc("@info a key no known object is encrypted with", "No known objects")
    }

    // A place of key.list: a bucket where known objects need the key.
    function placeText(place) {
        let where = useTarget(place)
        if (place.removed)
            where = place.where
                ? i18nc("%1 connection name, %2 bucket, %3 server", "%1 › %2 (connection removed, %3)", place.connectionName, place.bucket, place.where)
                : i18nc("%1 connection name, %2 bucket", "%1 › %2 (connection removed)", place.connectionName, place.bucket)
        if (place.objects === 0)
            return i18nc("%1 a connection and bucket", "Earlier objects in %1, how many still need the key is not known", where)
        return i18ncp("%2 a connection and bucket", "%1 object in %2", "%1 objects in %2", place.objects, where)
    }

    function useTarget(use) {
        const conn = connectionNames[use.connectionId] || use.connectionId
        return use.bucket ? conn + " › " + use.bucket : conn
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        MessageBanner {
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.pageMargin
            Layout.rightMargin: Tokens.pageMargin
            Layout.topMargin: Tokens.spacingLarge
            tone: "warning"
            text: i18n("The provider keeps no copy of SSE-C keys. Objects encrypted with a lost key cannot be recovered: keep a backup of every key outside this computer.")
        }
        MessageBanner {
            objectName: "keysError"
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.pageMargin
            Layout.rightMargin: Tokens.pageMargin
            Layout.topMargin: Tokens.spacingLarge
            visible: page.error !== ""
            tone: "negative"
            text: page.error
        }

        RowLayout {
            Layout.fillWidth: true
            Layout.fillHeight: true
            Layout.margins: Tokens.pageMargin
            spacing: Tokens.spacingXLarge

            // The list
            Card {
                Layout.fillWidth: true
                Layout.fillHeight: true

                contentItem: ColumnLayout {
                    spacing: 0

                    RowLayout {
                        Layout.fillWidth: true
                        Layout.margins: Tokens.spacing
                        spacing: Tokens.spacingLarge
                        Kirigami.SearchField {
                            objectName: "keySearch"
                            Layout.preferredWidth: Kirigami.Units.gridUnit * 16
                            implicitHeight: Tokens.controlHeight
                            placeholderText: i18nc("@info:placeholder", "Name or fingerprint")
                            onTextChanged: page.filter = text
                        }
                        HintLabel {
                            Layout.fillWidth: true
                            horizontalAlignment: Text.AlignRight
                            text: i18n("Where a key is used is set in the settings of a bucket.")
                            wrapMode: Text.NoWrap
                            elide: Text.ElideRight
                        }
                    }
                    Kirigami.Separator { Layout.fillWidth: true }
                    RowLayout {
                        Layout.fillWidth: true
                        Layout.leftMargin: Tokens.bannerPaddingH
                        Layout.rightMargin: Tokens.bannerPaddingH
                        spacing: Tokens.spacingLarge
                        ColumnTitle { text: i18nc("@title:column", "Name"); Layout.fillWidth: true }
                        ColumnTitle { text: i18nc("@title:column", "Fingerprint"); Layout.preferredWidth: Kirigami.Units.gridUnit * 11 }
                        ColumnTitle { text: i18nc("@title:column", "Used by"); Layout.preferredWidth: Kirigami.Units.gridUnit * 12 }
                        ColumnTitle { text: i18nc("@title:column objects encrypted with a key", "Objects"); Layout.preferredWidth: Kirigami.Units.gridUnit * 8 }
                        ColumnTitle { text: i18nc("@title:column", "Added"); Layout.preferredWidth: Kirigami.Units.gridUnit * 6 }
                    }
                    Kirigami.Separator { Layout.fillWidth: true }

                    QQC2.ScrollView {
                        Layout.fillWidth: true
                        Layout.fillHeight: true
                        ListView {
                            id: list
                            objectName: "keyList"
                            model: page.shown
                            clip: true
                            delegate: QQC2.ItemDelegate {
                                id: row
                                required property var modelData
                                width: ListView.view.width
                                implicitHeight: Tokens.rowHeightLarge
                                topPadding: 0
                                bottomPadding: 0
                                leftPadding: Tokens.bannerPaddingH
                                rightPadding: Tokens.bannerPaddingH
                                highlighted: modelData.id === page.selectedId
                                onClicked: page.selectedId = modelData.id
                                background: Rectangle {
                                    color: row.highlighted ? Tokens.toneBackground(row.Kirigami.Theme, "accent")
                                         : row.hovered ? Tokens.subtleBackground(row.Kirigami.Theme)
                                         : "transparent"
                                    Kirigami.Separator {
                                        anchors.left: parent.left
                                        anchors.right: parent.right
                                        anchors.bottom: parent.bottom
                                        opacity: 0.6
                                    }
                                }
                                contentItem: RowLayout {
                                    spacing: Tokens.spacingLarge
                                    RowLayout {
                                        Layout.fillWidth: true
                                        spacing: Tokens.spacing
                                        Kirigami.Icon {
                                            source: "dialog-password"
                                            implicitWidth: Tokens.iconSize
                                            implicitHeight: implicitWidth
                                        }
                                        QQC2.Label {
                                            text: row.modelData.name
                                            font.weight: Font.Medium
                                            color: row.highlighted ? Tokens.toneText(row.Kirigami.Theme, "accent") : row.Kirigami.Theme.textColor
                                            elide: Text.ElideRight
                                            Layout.fillWidth: true
                                        }
                                    }
                                    QQC2.Label {
                                        Layout.preferredWidth: Kirigami.Units.gridUnit * 11
                                        text: Format.fingerprint(row.modelData.fingerprint)
                                        font: Tokens.monoFont
                                        elide: Text.ElideRight
                                    }
                                    Item {
                                        Layout.preferredWidth: Kirigami.Units.gridUnit * 12
                                        implicitHeight: usedBadge.visible ? usedBadge.implicitHeight : unusedLabel.implicitHeight
                                        Badge {
                                            id: usedBadge
                                            visible: row.modelData.uses.length > 0
                                            width: Math.min(implicitWidth, parent.width)
                                            anchors.verticalCenter: parent.verticalCenter
                                            tone: "info"
                                            small: false
                                            text: page.usageText(row.modelData)
                                        }
                                        HintLabel {
                                            id: unusedLabel
                                            visible: !usedBadge.visible
                                            width: parent.width
                                            anchors.verticalCenter: parent.verticalCenter
                                            wrapMode: Text.NoWrap
                                            elide: Text.ElideRight
                                            text: page.usageText(row.modelData)
                                        }
                                    }
                                    QQC2.Label {
                                        Layout.preferredWidth: Kirigami.Units.gridUnit * 8
                                        text: page.objectsText(row.modelData)
                                        color: row.modelData.knownObjects > 0 ? Kirigami.Theme.textColor : Tokens.secondaryText(Kirigami.Theme)
                                        elide: Text.ElideRight
                                    }
                                    QQC2.Label {
                                        Layout.preferredWidth: Kirigami.Units.gridUnit * 6
                                        text: Qt.formatDate(new Date(row.modelData.created), Qt.locale(), Locale.ShortFormat)
                                        color: Tokens.secondaryText(row.Kirigami.Theme)
                                        elide: Text.ElideRight
                                    }
                                }
                            }

                            Kirigami.PlaceholderMessage {
                                anchors.centerIn: parent
                                width: parent.width - Kirigami.Units.gridUnit * 4
                                visible: list.count === 0 && !page.loading
                                icon.name: "dialog-password"
                                text: page.keys.length === 0 ? i18n("No encryption keys") : i18n("No matching keys")
                                explanation: page.keys.length === 0
                                             ? i18n("Import a key to read objects encrypted with it, or to encrypt new uploads.") : ""
                                helpfulAction: Kirigami.Action {
                                    enabled: page.keys.length === 0
                                    text: i18nc("@action:button", "Import Key…")
                                    icon.name: "document-import"
                                    onTriggered: importDialog.open()
                                }
                            }
                        }
                    }
                }
            }

            // The selected key
            Card {
                id: detail
                objectName: "keyDetail"
                visible: page.selected !== null
                Layout.preferredWidth: Kirigami.Units.gridUnit * 22
                Layout.fillHeight: true

                contentItem: ColumnLayout {
                    spacing: Tokens.spacingXLarge

                    ColumnLayout {
                        Layout.fillWidth: true
                        Layout.margins: Tokens.cardPadding - 1
                        spacing: Tokens.spacingXLarge

                        ColumnLayout {
                            spacing: Tokens.spacingTiny
                            Layout.fillWidth: true
                            SectionLabel { text: i18nc("@title", "SSE-C key · AES-256") }
                            RowLayout {
                                Layout.fillWidth: true
                                QQC2.Label {
                                    objectName: "keyDetailName"
                                    text: page.selected ? page.selected.name : ""
                                    font: Tokens.headingFont
                                    elide: Text.ElideRight
                                    Layout.fillWidth: true
                                }
                                QQC2.ToolButton {
                                    icon.name: "edit-rename"
                                    text: i18nc("@action:button", "Rename")
                                    display: QQC2.AbstractButton.IconOnly
                                    implicitWidth: Tokens.controlHeight
                                    implicitHeight: Tokens.controlHeight
                                    QQC2.ToolTip.text: text
                                    QQC2.ToolTip.visible: hovered
                                    onClicked: renameDialog.edit(page.selected)
                                }
                            }
                            HintLabel {
                                text: page.selected ? i18nc("%1 date", "Added %1", Format.dateTime(new Date(page.selected.created))) : ""
                            }
                        }

                        Rectangle {
                            Layout.fillWidth: true
                            implicitHeight: fingerprintColumn.implicitHeight + 2 * Tokens.spacingLarge
                            radius: Tokens.radiusSmall
                            color: Tokens.subtleBackground(Kirigami.Theme)
                            border.width: 1
                            border.color: Tokens.separatorColor(Kirigami.Theme)

                            ColumnLayout {
                                id: fingerprintColumn
                                anchors.fill: parent
                                anchors.margins: Tokens.spacingLarge
                                spacing: Tokens.spacingSmall
                                HintLabel { text: i18n("Fingerprint") }
                                RowLayout {
                                    QQC2.Label {
                                        objectName: "keyDetailFingerprint"
                                        Layout.fillWidth: true
                                        text: page.selected ? Format.fingerprint(page.selected.fingerprint) : ""
                                        font.family: Tokens.monoFont.family
                                        font.pointSize: Tokens.monoFont.pointSize * 1.25
                                    }
                                    QQC2.ToolButton {
                                        icon.name: "edit-copy"
                                        text: i18nc("@action:button", "Copy Fingerprint")
                                        display: QQC2.AbstractButton.IconOnly
                                        implicitWidth: Tokens.controlHeight
                                        implicitHeight: Tokens.controlHeight
                                        QQC2.ToolTip.text: text
                                        QQC2.ToolTip.visible: hovered
                                        onClicked: {
                                            KeyInspector.copyToClipboard(Format.fingerprint(page.selected.fingerprint))
                                            applicationWindow().showPassiveNotification(i18n("Fingerprint copied"))
                                        }
                                    }
                                }
                                HintLabel {
                                    Layout.fillWidth: true
                                    text: i18n("This is not the key but a hash of it: a backup copy can be compared with it. The application never shows the key itself.")
                                }
                            }
                        }

                        ColumnLayout {
                            spacing: Tokens.spacing
                            Layout.fillWidth: true
                            QQC2.Label {
                                objectName: "keyDetailUses"
                                text: page.selected ? i18nc("%1 number of places", "Default in · %1", page.selected.uses.length) : ""
                                font.weight: Font.DemiBold
                            }
                            Rectangle {
                                visible: !!page.selected && page.selected.uses.length > 0
                                Layout.fillWidth: true
                                implicitHeight: useColumn.implicitHeight + 2
                                radius: Tokens.radiusSmall
                                color: Tokens.separatorColor(Kirigami.Theme)
                                border.width: 1
                                border.color: Tokens.frameColor(Kirigami.Theme)

                                ColumnLayout {
                                    id: useColumn
                                    anchors.fill: parent
                                    anchors.margins: 1
                                    spacing: 1
                                    Repeater {
                                        model: page.selected ? page.selected.uses : []
                                        delegate: Rectangle {
                                            id: useRow
                                            required property var modelData
                                            Layout.fillWidth: true
                                            color: Kirigami.Theme.backgroundColor
                                            implicitHeight: useInfo.implicitHeight + 2 * Tokens.bannerPaddingV
                                            ColumnLayout {
                                                id: useInfo
                                                anchors.fill: parent
                                                anchors.leftMargin: Tokens.bannerPaddingH
                                                anchors.rightMargin: Tokens.bannerPaddingH
                                                anchors.topMargin: Tokens.bannerPaddingV
                                                anchors.bottomMargin: Tokens.bannerPaddingV
                                                spacing: 0
                                                Kirigami.LinkButton {
                                                    Layout.fillWidth: true
                                                    horizontalAlignment: Text.AlignLeft
                                                    text: page.useTarget(useRow.modelData)
                                                    elide: Text.ElideMiddle
                                                    enabled: !!useRow.modelData.bucket
                                                    onClicked: applicationWindow().showBucketEncryption(useRow.modelData.connectionId, useRow.modelData.bucket)
                                                }
                                                HintLabel {
                                                    text: useRow.modelData.bucket ? i18nc("@info where a key is used", "Bucket")
                                                                                  : i18nc("@info where a key is used", "Connection · for buckets without a key of their own")
                                                    wrapMode: Text.NoWrap
                                                    elide: Text.ElideRight
                                                    Layout.fillWidth: true
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }

                        // What the key still decrypts: the known objects and the buckets
                        // they are in, also of removed connections.
                        ColumnLayout {
                            spacing: Tokens.spacing
                            Layout.fillWidth: true
                            QQC2.Label {
                                objectName: "keyDetailObjects"
                                Layout.fillWidth: true
                                wrapMode: Text.Wrap
                                font.weight: Font.DemiBold
                                text: !page.selected ? ""
                                      : page.selected.knownObjects > 0
                                      ? i18np("%1 known object is encrypted with this key.", "%1 known objects are encrypted with this key.", page.selected.knownObjects)
                                      : page.selected.places.length > 0
                                      ? i18np("Objects in %1 bucket were encrypted with this key. None is known now, but older versions may still need it.",
                                              "Objects in %1 buckets were encrypted with this key. None is known now, but older versions may still need it.",
                                              page.selected.places.length)
                                      : i18n("No known object is encrypted with this key.")
                            }
                            Rectangle {
                                visible: !!page.selected && page.selected.places.length > 0
                                Layout.fillWidth: true
                                implicitHeight: placeColumn.implicitHeight + 2
                                radius: Tokens.radiusSmall
                                color: Tokens.separatorColor(Kirigami.Theme)
                                border.width: 1
                                border.color: Tokens.frameColor(Kirigami.Theme)

                                ColumnLayout {
                                    id: placeColumn
                                    anchors.fill: parent
                                    anchors.margins: 1
                                    spacing: 1
                                    Repeater {
                                        objectName: "keyDetailPlaces"
                                        model: page.selected ? page.selected.places : []
                                        delegate: Rectangle {
                                            id: placeRow
                                            required property var modelData
                                            Layout.fillWidth: true
                                            color: Kirigami.Theme.backgroundColor
                                            implicitHeight: placeLabel.implicitHeight + 2 * Tokens.bannerPaddingV
                                            QQC2.Label {
                                                id: placeLabel
                                                anchors.fill: parent
                                                anchors.leftMargin: Tokens.bannerPaddingH
                                                anchors.rightMargin: Tokens.bannerPaddingH
                                                anchors.topMargin: Tokens.bannerPaddingV
                                                anchors.bottomMargin: Tokens.bannerPaddingV
                                                text: page.placeText(placeRow.modelData)
                                                elide: Text.ElideMiddle
                                                color: placeRow.modelData.removed ? Tokens.toneText(Kirigami.Theme, "warning")
                                                                                  : Kirigami.Theme.textColor
                                            }
                                        }
                                    }
                                }
                            }
                            HintLabel {
                                Layout.fillWidth: true
                                text: i18n("Which keys the stored objects are encrypted with is shown in the Encryption column of the browser.")
                            }
                        }
                    }

                    Item { Layout.fillHeight: true }

                    FooterBar {
                        subtle: true
                        Layout.fillWidth: true
                        leading: AccentButton {
                            objectName: "keyDelete"
                            kind: "destructiveOutline"
                            text: i18nc("@action:button", "Delete…")
                            icon.name: "edit-delete"
                            implicitHeight: Tokens.controlHeightMedium
                            enabled: !!page.selected && page.selected.uses.length === 0
                            onClicked: deleteDialog.ask(page.selected)
                        }
                        HintLabel {
                            objectName: "keyDeleteWhy"
                            Layout.fillWidth: true
                            visible: !!page.selected && page.selected.uses.length > 0
                            text: page.selected
                                  ? i18np("It cannot be deleted: the key is a default in %1 place. Change that first, otherwise new uploads there would go without a key.",
                                          "It cannot be deleted: the key is a default in %1 places. Change that first, otherwise new uploads there would go without a key.",
                                          page.selected.uses.length)
                                  : ""
                        }
                    }
                }
            }
        }
    }

    KeyImportDialog {
        id: importDialog
        objectName: "keyImportDialog"
        onImported: key => {
            page.selectedId = key.id
            page.load()
        }
    }

    AppDialog {
        id: renameDialog

        property string keyId

        function edit(key) {
            keyId = key.id
            renameField.text = key.name
            open()
            renameField.forceActiveFocus()
        }
        function submit() {
            if (renameField.text.trim() === "")
                return
            page.rename(keyId, renameField.text.trim())
            close()
        }

        title: i18nc("@title:dialog", "Rename Key")
        preferredWidth: Kirigami.Units.gridUnit * 24
        primaryAction: Kirigami.Action {
            text: i18nc("@action:button", "Rename")
            enabled: renameField.text.trim() !== ""
            onTriggered: renameDialog.submit()
        }

        QQC2.TextField {
            id: renameField
            implicitHeight: Tokens.controlHeightLarge
            implicitWidth: Kirigami.Units.gridUnit * 20
            onAccepted: renameDialog.submit()
        }
    }

    DangerConfirm {
        id: deleteDialog
        objectName: "keyDeleteDialog"

        property string keyId
        property int objects: 0
        property int places: 0

        function ask(key) {
            keyId = key.id
            objects = key.knownObjects
            places = key.places.length
            confirmText = key.name
            open()
        }

        title: i18nc("@title:dialog", "Delete Encryption Key")
        message: objects === 0 && places > 0
                 ? i18np("Objects in %1 bucket were encrypted with this key, and older versions of them may still need it. After the deletion they cannot be read: the application keeps no other copy of the key, and the provider keeps none either. Delete the key only if you have a copy of it elsewhere.",
                         "Objects in %1 buckets were encrypted with this key, and older versions of them may still need it. After the deletion they cannot be read: the application keeps no other copy of the key, and the provider keeps none either. Delete the key only if you have a copy of it elsewhere.",
                         places)
                 : objects > 0
                 ? i18np("%1 known object is encrypted with this key. After the deletion it cannot be read: the application keeps no other copy of the key, and the provider keeps none either. Delete the key only if you have a copy of it elsewhere.",
                         "%1 known objects are encrypted with this key. After the deletion they cannot be read: the application keeps no other copy of the key, and the provider keeps none either. Delete the key only if you have a copy of it elsewhere.",
                         objects)
                 : i18n("The key is removed from this computer. Objects encrypted with it stay in the storage and become unreadable unless you have a copy of the key.")
        onConfirmed: page.remove(keyId, objects, places)
    }
}
