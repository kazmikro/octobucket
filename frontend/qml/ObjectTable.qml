// SPDX-License-Identifier: Apache-2.0
// Object listing: sortable columns, multi-selection (Ctrl/Shift), keyboard
// navigation, lazy paging on scroll, drop files to upload. With serverCopy:
// cut/copy/paste of objects (ObjectClipboard), rows dragged onto folders.
import QtCore
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

QQC2.Pane {
    id: root

    property S3ObjectModel model
    property bool hasBucket: false
    property bool searching: false
    // Saved encryption keys: id → name, for the Encryption column.
    property var keyNames: ({})
    // The connection copies on the server: copy/move, clipboard, dragging.
    property bool serverCopy: false
    // It can also move (cut, Move To…, dragging without Ctrl).
    property bool canMove: true
    // Why the bucket takes no writes now ("" = it does): drops and Paste
    // into it are refused with this text.
    property string writesRefused: ""

    signal downloadRequested()
    signal deleteRequested()
    signal filesDropped(var urls)
    signal copyToRequested()
    signal moveToRequested()
    signal clipRequested(bool cut)
    signal pasteRequested()
    signal refreshRequested()
    signal exportListRequested()
    // json: the dragged selection (see dragData); copy: else move.
    signal objectsDropped(string json, string destPrefix, bool copy)

    readonly property string objectsMimeType: "application/x-octobucket-objects"

    // The selection as a drag carries it.
    function dragData() {
        return JSON.stringify({ connectionId: model.connectionId, bucket: model.bucket, prefix: model.prefix,
                                keys: model.selectedKeys(), prefixes: model.selectedPrefixes() })
    }

    function handleObjectsDrop(json, destPrefix, action) {
        if (json && model && !model.stale)
            objectsDropped(json, destPrefix, action === Qt.CopyAction)
    }

    readonly property var defaultWidths: ({
        sizeWidth: Kirigami.Units.gridUnit * 6,
        dateWidth: Kirigami.Units.gridUnit * 9,
        classWidth: Kirigami.Units.gridUnit * 7,
        encryptionWidth: Kirigami.Units.gridUnit * 11
    })
    property real sizeWidth: defaultWidths.sizeWidth
    property real dateWidth: defaultWidths.dateWidth
    property real classWidth: defaultWidths.classWidth
    property real encryptionWidth: defaultWidths.encryptionWidth
    readonly property real nameMinimumWidth: Kirigami.Units.gridUnit * 8
    // The storage has storage classes / encryption (its profile says so).
    property bool classColumn: true
    property bool encryptionColumn: true
    // The storage class gives way first when the table gets narrow.
    readonly property bool showClass: classColumn
                                      && width - sizeWidth - dateWidth - classWidth
                                         - (encryptionColumn ? encryptionWidth : 0)
                                         > Kirigami.Units.gridUnit * 15

    Settings {
        category: "ObjectTable"
        property alias sizeWidth: root.sizeWidth
        property alias dateWidth: root.dateWidth
        property alias classWidth: root.classWidth
        property alias encryptionWidth: root.encryptionWidth
    }

    component Grip: ColumnHandle {
        target: root
        defaultWidth: root.defaultWidths[key]
        room: nameHeader.width - root.nameMinimumWidth
    }

    padding: 0
    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false
    background: Rectangle { color: Kirigami.Theme.backgroundColor }

    component HeaderButton: QQC2.AbstractButton {
        id: headerButton
        required property int column
        property alias label: lbl.text
        property int align: Qt.AlignLeft
        // Until the whole listing is held, it stays in the backend's order.
        enabled: !root.model || root.model.sortable
        onClicked: root.model.sortBy(column)
        leftPadding: Tokens.spacing
        rightPadding: Tokens.spacing
        topPadding: Tokens.spacing
        bottomPadding: Tokens.spacing
        background: Rectangle {
            color: headerButton.hovered && headerButton.enabled
                   ? Kirigami.ColorUtils.tintWithAlpha(Kirigami.Theme.backgroundColor, Kirigami.Theme.highlightColor, 0.06)
                   : "transparent"
        }
        contentItem: RowLayout {
            spacing: Tokens.spacingSmall
            ColumnTitle {
                id: lbl
                Layout.fillWidth: true
                topPadding: 0
                bottomPadding: 0
                horizontalAlignment: headerButton.align === Qt.AlignRight ? Text.AlignRight : Text.AlignLeft
            }
            Kirigami.Icon {
                visible: root.model && root.model.sortColumn === headerButton.column
                source: root.model && root.model.sortDescending ? "sort-name-desc" : "sort-name"
                color: Tokens.secondaryText(Kirigami.Theme)
                implicitWidth: Tokens.px(14)
                implicitHeight: implicitWidth
            }
        }
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        RowLayout {
            visible: root.hasBucket
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.spacing
            Layout.rightMargin: Tokens.spacing
            spacing: 0
            HeaderButton { id: nameHeader; column: S3ObjectModel.NameColumn; label: i18nc("@title:column", "Name"); Layout.fillWidth: true }
            HeaderButton {
                column: S3ObjectModel.SizeColumn
                label: i18nc("@title:column", "Size")
                align: Qt.AlignRight
                Layout.preferredWidth: root.sizeWidth
                Grip { objectName: "sizeGrip"; key: "sizeWidth" }
            }
            HeaderButton {
                column: S3ObjectModel.ModifiedColumn
                label: i18nc("@title:column", "Modified")
                Layout.preferredWidth: root.dateWidth
                Layout.leftMargin: Kirigami.Units.largeSpacing
                Grip { key: "dateWidth"; gap: Kirigami.Units.largeSpacing }
            }
            HeaderButton {
                column: S3ObjectModel.ClassColumn
                label: i18nc("@title:column", "Class")
                Layout.preferredWidth: root.classWidth
                visible: root.showClass
                Grip { key: "classWidth" }
            }
            ColumnTitle {
                Layout.preferredWidth: root.encryptionWidth
                visible: root.encryptionColumn
                leftPadding: Tokens.spacing
                rightPadding: Tokens.spacing
                text: i18nc("@title:column", "Encryption")
                Grip { key: "encryptionWidth" }
            }
        }
        Rectangle {
            Layout.fillWidth: true
            implicitHeight: 1
            visible: root.hasBucket
            color: Tokens.separatorColor(Kirigami.Theme)
        }

        QQC2.ScrollView {
            Layout.fillWidth: true
            Layout.fillHeight: true

            ListView {
                id: list
                objectName: "objectList"
                model: root.model
                clip: true
                activeFocusOnTab: true
                keyNavigationEnabled: false
                // A mouse drag drags rows (to folders), it does not flick.
                acceptedButtons: root.serverCopy ? Qt.NoButton : Qt.LeftButton
                reuseItems: true
                currentIndex: root.model ? root.model.currentRow : -1
                // Rows of the previous folder wait for the new one dimmed,
                // unless it comes quickly.
                readonly property bool stale: root.model ? root.model.stale : false
                property bool dimmed: false
                opacity: dimmed ? 0.5 : 1
                onStaleChanged: if (!stale) dimmed = false
                Timer {
                    interval: 150
                    running: list.stale
                    onTriggered: list.dimmed = true
                }
                // Swallows clicks on the stale rows. On the view itself, not
                // its scrolling content.
                MouseArea {
                    parent: list
                    anchors.fill: parent
                    z: 1
                    visible: list.stale
                    acceptedButtons: Qt.AllButtons & ~(Qt.BackButton | Qt.ForwardButton)
                }

                // Right click below the rows: actions on the folder itself.
                TapHandler {
                    acceptedButtons: Qt.RightButton
                    enabled: root.hasBucket
                    onTapped: eventPoint => {
                        const p = eventPoint.position
                        if (list.indexAt(p.x + list.contentX, p.y + list.contentY) < 0)
                            areaMenu.popup()
                    }
                }

                property real savedContentY: 0
                Connections {
                    target: root.model
                    function onModelAboutToBeReset() { list.savedContentY = list.contentY }
                    function onModelReset() { encryptionTimer.restart() }
                    // A fresh copy of the same folder keeps the scroll position.
                    function onRefreshed() {
                        Qt.callLater(() => list.contentY = Math.max(list.originY,
                            Math.min(list.savedContentY, list.originY + list.contentHeight - list.height)))
                    }
                    function onFocusRow(row) {
                        Qt.callLater(() => list.positionViewAtIndex(row, ListView.Center))
                    }
                }

                // Typing a name moves to the first row starting with it.
                property string typed: ""
                Timer {
                    id: typedTimer
                    interval: 1000
                    onTriggered: list.typed = ""
                }
                function typeAhead(text) {
                    // A repeated first letter steps through the rows starting with it.
                    const again = list.typed === text
                    list.typed = again ? text : list.typed + text
                    typedTimer.restart()
                    const from = list.typed.length === 1 ? currentIndex + 1 : Math.max(0, currentIndex)
                    const row = root.model.rowStartingWith(list.typed, from)
                    if (row >= 0)
                        moveTo(row, S3ObjectModel.Replace)
                }

                // Lazy paging: load the next page as the end comes into view.
                onAtYEndChanged: if (atYEnd && root.model && root.model.hasMore && !root.model.loading) root.model.loadMore()

                // Encryption is asked for the rows in view only, once the
                // view has come to rest.
                function checkVisibleEncryption() {
                    if (!root.model || count === 0 || !root.visible)
                        return
                    const first = Math.max(0, indexAt(1, contentY + 1))
                    let last = indexAt(1, contentY + height - 1)
                    if (last < 0)
                        last = count - 1
                    root.model.checkEncryption(first, last)
                }
                onContentYChanged: encryptionTimer.restart()
                onCountChanged: encryptionTimer.restart()
                onHeightChanged: encryptionTimer.restart()
                Timer {
                    id: encryptionTimer
                    interval: 200
                    onTriggered: list.checkVisibleEncryption()
                }

                function moveTo(row, mode) {
                    if (row < 0 || row >= count)
                        return
                    root.model.select(row, mode)
                    positionViewAtIndex(row, ListView.Contain)
                }

                Keys.onPressed: event => {
                    // Accepted by default: keys not handled below must go on to the parents.
                    event.accepted = false
                    // Alt+arrows navigate (the page takes them as a shortcut override).
                    if (event.modifiers & Qt.AltModifier)
                        return
                    const m = root.model
                    const shift = event.modifiers & Qt.ShiftModifier
                    const mode = shift ? S3ObjectModel.Range : S3ObjectModel.Replace
                    const cur = Math.max(-1, list.currentIndex)
                    switch (event.key) {
                    case Qt.Key_Down: moveTo(cur + 1, mode); break
                    case Qt.Key_Up: moveTo(Math.max(0, cur - 1), mode); break
                    case Qt.Key_Home: moveTo(0, mode); break
                    case Qt.Key_End: moveTo(count - 1, mode); break
                    case Qt.Key_PageDown: moveTo(Math.min(count - 1, cur + 15), mode); break
                    case Qt.Key_PageUp: moveTo(Math.max(0, cur - 15), mode); break
                    case Qt.Key_Return:
                    case Qt.Key_Enter: if (cur >= 0) m.enter(cur); break
                    case Qt.Key_Backspace: m.up(); break
                    case Qt.Key_A:
                        if (event.modifiers & Qt.ControlModifier) m.selectAll()
                        else return
                        break
                    case Qt.Key_Escape: m.clearSelection(); break
                    case Qt.Key_C:
                    case Qt.Key_X:
                        if (!(event.modifiers & Qt.ControlModifier) || !root.serverCopy || m.selectedCount === 0
                                || event.key === Qt.Key_X && !root.canMove)
                            return
                        root.clipRequested(event.key === Qt.Key_X)
                        break
                    case Qt.Key_V:
                        if (!(event.modifiers & Qt.ControlModifier) || !root.serverCopy
                                || root.writesRefused !== "")
                            return
                        root.pasteRequested()
                        break
                    default:
                        if (event.modifiers & (Qt.ControlModifier | Qt.AltModifier | Qt.MetaModifier)
                                || event.text.trim() === "" || event.text < " ")
                            return
                        typeAhead(event.text)
                    }
                    event.accepted = true
                }

                delegate: QQC2.ItemDelegate {
                    id: row
                    required property int index
                    required property string key
                    required property string name
                    required property bool isFolder
                    required property var size
                    required property var lastModified
                    required property string storageClass
                    required property bool selected
                    required property string encryption
                    required property string encryptionKeyId
                    required property bool encryptionPending

                    width: ListView.view.width
                    implicitHeight: Tokens.rowHeight
                    highlighted: selected
                    opacity: ObjectClipboard.isCut(root.model.connectionId, root.model.bucket, key) ? 0.5 : 1

                    background: Rectangle {
                        color: {
                            const t = row.Kirigami.Theme
                            if (row.selected)
                                return Tokens.toneBackground(t, "accent")
                            if (row.down)
                                return Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, t.highlightColor, 0.15)
                            if (row.hovered)
                                return Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, t.highlightColor, 0.06)
                            return "transparent"
                        }
                        Rectangle {
                            anchors.left: parent.left
                            anchors.right: parent.right
                            anchors.bottom: parent.bottom
                            height: 1
                            color: Tokens.mix(row.Kirigami.Theme.backgroundColor, row.Kirigami.Theme.textColor, 0.07)
                        }
                    }

                    // Dragging a row drags the selection (the row joins it first).
                    DragHandler {
                        id: dragHandler
                        target: null
                        enabled: !list.stale && root.serverCopy
                        acceptedButtons: Qt.LeftButton
                        // Flicking must not take the drag over.
                        grabPermissions: PointerHandler.CanTakeOverFromAnything
                        onActiveChanged: {
                            if (active) {
                                if (!row.selected)
                                    root.model.select(row.index, S3ObjectModel.Replace)
                                row.Drag.mimeData = { [root.objectsMimeType]: root.dragData() }
                            }
                            row.Drag.active = active
                        }
                    }
                    Drag.dragType: Drag.Automatic
                    Drag.supportedActions: root.canMove ? Qt.MoveAction | Qt.CopyAction : Qt.CopyAction
                    Drag.proposedAction: root.canMove ? Qt.MoveAction : Qt.CopyAction

                    DropArea {
                        anchors.fill: parent
                        enabled: !list.stale && row.isFolder && root.serverCopy && root.writesRefused === ""
                        keys: [root.objectsMimeType]
                        onDropped: drop => {
                            root.handleObjectsDrop(drop.getDataAsString(root.objectsMimeType), row.key, drop.proposedAction)
                            drop.accept(drop.proposedAction)
                        }
                        Rectangle {
                            anchors.fill: parent
                            visible: parent.containsDrag
                            color: Qt.alpha(Kirigami.Theme.highlightColor, 0.2)
                            border.color: Kirigami.Theme.highlightColor
                        }
                    }
                    topPadding: 0
                    bottomPadding: 0
                    leftPadding: Tokens.pageMargin
                    rightPadding: Tokens.spacing

                    // Folders open the way the platform opens files (KDE: single
                    // or double click, per its settings).
                    onClicked: {
                        list.forceActiveFocus()
                        if (isFolder && Qt.styleHints.singleClickActivation)
                            root.model.enter(index)
                        else
                            root.model.select(index, S3ObjectModel.Replace)
                    }
                    onDoubleClicked: if (isFolder && !Qt.styleHints.singleClickActivation) root.model.enter(index)

                    TapHandler {
                        acceptedModifiers: Qt.ControlModifier
                        onTapped: { list.forceActiveFocus(); root.model.select(row.index, S3ObjectModel.Toggle) }
                    }
                    TapHandler {
                        acceptedModifiers: Qt.ShiftModifier
                        onTapped: { list.forceActiveFocus(); root.model.select(row.index, S3ObjectModel.Range) }
                    }
                    TapHandler {
                        acceptedButtons: Qt.RightButton
                        onTapped: {
                            if (!row.selected)
                                root.model.select(row.index, S3ObjectModel.Replace)
                            contextMenu.popup()
                        }
                    }

                    contentItem: RowLayout {
                        spacing: 0
                        RowLayout {
                            Layout.fillWidth: true
                            spacing: Tokens.spacing
                            Kirigami.Icon {
                                source: row.isFolder ? "folder" : "text-x-generic"
                                implicitWidth: Tokens.iconSize
                                implicitHeight: implicitWidth
                            }
                            QQC2.Label {
                                text: row.name
                                elide: Text.ElideMiddle
                                Layout.fillWidth: true
                            }
                        }
                        QQC2.Label {
                            Layout.preferredWidth: root.sizeWidth
                            rightPadding: Tokens.spacing
                            horizontalAlignment: Text.AlignRight
                            text: row.isFolder ? "—" : Format.size(row.size)
                            font.features: { "tnum": 1 }
                        }
                        QQC2.Label {
                            Layout.preferredWidth: root.dateWidth
                            Layout.leftMargin: Kirigami.Units.largeSpacing
                            leftPadding: Tokens.spacing
                            text: row.isFolder ? "—" : Format.dateTime(row.lastModified)
                            color: Tokens.secondaryText(Kirigami.Theme)
                            elide: Text.ElideRight
                        }
                        QQC2.Label {
                            Layout.preferredWidth: root.classWidth
                            visible: root.showClass
                            leftPadding: Tokens.spacing
                            text: row.isFolder ? "—" : row.storageClass
                            color: Tokens.secondaryText(Kirigami.Theme)
                            elide: Text.ElideRight
                        }
                        Item {
                            Layout.preferredWidth: root.encryptionWidth
                            Layout.fillHeight: true
                            visible: root.encryptionColumn
                            EncryptionChip {
                                anchors.fill: parent
                                anchors.leftMargin: Tokens.spacing
                                visible: !row.isFolder
                                mode: row.encryption
                                pending: row.encryptionPending
                                keyName: root.keyNames[row.encryptionKeyId] || ""
                            }
                        }
                    }
                }

                // "Loading more" overlay (a ListView footer would feed back into
                // the Pane's implicit size and re-create itself while loading).
                QQC2.BusyIndicator {
                    anchors.horizontalCenter: parent.horizontalCenter
                    anchors.bottom: parent.bottom
                    running: root.model && root.model.loading && list.count > 0
                    visible: running
                }

                Kirigami.PlaceholderMessage {
                    anchors.centerIn: parent
                    width: parent.width - Kirigami.Units.gridUnit * 4
                    visible: list.count === 0 && !(root.model && root.model.loading)
                    icon.name: !root.hasBucket ? "folder-cloud"
                               : root.model.errorString !== "" ? "dialog-error"
                               : root.searching ? "search" : "folder-open"
                    text: !root.hasBucket ? i18n("Select a bucket")
                          : root.model.errorString !== "" ? i18n("Cannot list this folder")
                          : root.searching ? i18n("No matching objects")
                          : i18n("This folder is empty")
                    explanation: !root.hasBucket ? i18n("Pick a bucket in the sidebar, or add a connection first.")
                                 : root.model.errorString !== "" ? (BackendTexts.detail(root.model.errorDetail) || root.model.errorString)
                                 : root.searching ? "" : i18n("Drop files here to upload them.")
                }

                QQC2.BusyIndicator {
                    anchors.centerIn: parent
                    running: list.count === 0 && root.model && root.model.loading
                    visible: running
                }
            }
        }
    }

    // Drop files/folders from Dolphin to upload into the current folder.
    DropArea {
        anchors.fill: parent
        enabled: root.hasBucket
        keys: ["text/uri-list"]
        onDropped: drop => {
            if (root.writesRefused !== "") {
                drop.accepted = false
                return
            }
            if (drop.hasUrls) {
                root.filesDropped(drop.urls)
                drop.acceptProposedAction()
            }
        }
        Rectangle {
            anchors.fill: parent
            visible: parent.containsDrag
            color: Qt.alpha(root.writesRefused !== "" ? Kirigami.Theme.negativeBackgroundColor : Kirigami.Theme.highlightColor, 0.15)
            border.color: root.writesRefused !== "" ? Kirigami.Theme.negativeTextColor : Kirigami.Theme.highlightColor
            border.width: 2
            QQC2.Label {
                objectName: "dropLabel"
                anchors.centerIn: parent
                width: Math.min(implicitWidth, parent.width - Kirigami.Units.gridUnit * 2)
                horizontalAlignment: Text.AlignHCenter
                wrapMode: Text.Wrap
                text: root.writesRefused !== "" ? root.writesRefused
                      : i18n("Drop to upload into “%1”", root.model ? (root.model.prefix || root.model.bucket) : "")
                font.bold: true
            }
        }
    }

    QQC2.Menu {
        id: contextMenu
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Open")
            icon.name: "document-open-folder"
            visible: !!(root.model && root.model.selectedCount === 1 && root.model.get(root.model.currentRow).isFolder)
            height: visible ? implicitHeight : 0
            onTriggered: root.model.enter(root.model.currentRow)
        }
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Download…")
            icon.name: "cloud-download"
            onTriggered: root.downloadRequested()
        }
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Copy Key")
            icon.name: "edit-copy"
            enabled: root.model && root.model.selectedCount === 1
            onTriggered: clipboardHelper.copy(root.model.get(root.model.currentRow).key)
        }
        QQC2.MenuSeparator { visible: root.serverCopy }
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Cut")
            icon.name: "edit-cut"
            visible: root.serverCopy
            height: visible ? implicitHeight : 0
            enabled: root.canMove
            onTriggered: root.clipRequested(true)
        }
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Copy")
            icon.name: "edit-copy"
            visible: root.serverCopy
            height: visible ? implicitHeight : 0
            onTriggered: root.clipRequested(false)
        }
        QQC2.MenuItem {
            objectName: "copyToItem"
            text: i18nc("@action:inmenu", "Copy To…")
            icon.name: "edit-copy"
            visible: root.serverCopy
            height: visible ? implicitHeight : 0
            onTriggered: root.copyToRequested()
        }
        QQC2.MenuItem {
            objectName: "moveToItem"
            text: i18nc("@action:inmenu", "Move To…")
            icon.name: "edit-move"
            visible: root.serverCopy
            height: visible ? implicitHeight : 0
            enabled: root.canMove
            onTriggered: root.moveToRequested()
        }
        QQC2.MenuSeparator {}
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Delete…")
            icon.name: "edit-delete"
            onTriggered: root.deleteRequested()
        }
        QQC2.MenuSeparator {}
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Refresh")
            icon.name: "view-refresh"
            onTriggered: root.refreshRequested()
        }
    }

    QQC2.Menu {
        id: areaMenu
        objectName: "objectAreaMenu"
        QQC2.MenuItem {
            objectName: "refreshItem"
            text: i18nc("@action:inmenu", "Refresh")
            icon.name: "view-refresh"
            onTriggered: root.refreshRequested()
        }
        QQC2.MenuItem {
            text: i18nc("@action:inmenu", "Paste")
            icon.name: "edit-paste"
            visible: root.serverCopy
            height: visible ? implicitHeight : 0
            enabled: ObjectClipboard.count > 0 && root.writesRefused === ""
            onTriggered: root.pasteRequested()
        }
        QQC2.MenuSeparator {}
        QQC2.MenuItem {
            objectName: "exportListItem"
            text: i18nc("@action:inmenu", "Export File List…")
            icon.name: "document-export"
            enabled: root.hasBucket
            onTriggered: root.exportListRequested()
        }
    }

    // TextEdit as a portable clipboard writer.
    TextEdit {
        id: clipboardHelper
        visible: false
        function copy(text) {
            clipboardHelper.text = text
            clipboardHelper.selectAll()
            clipboardHelper.copy()
        }
    }
}
