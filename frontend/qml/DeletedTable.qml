// SPDX-License-Identifier: Apache-2.0
// "Deleted objects": keys hidden by a delete marker under the current folder
// (recursively). Restore removes the marker; no data is copied.
import QtCore
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Dialogs
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

QQC2.Pane {
    id: root

    property S3DeletedModel model
    property string connectionId
    property string bucket
    // Why the bucket takes no writes now ("" = it does): a restore brings
    // objects back into it, and is not offered then.
    property string writesRefused: ""

    signal keySelected(string key)
    signal changed()

    property bool busy: false
    property string message: ""
    // "positive", "warning" (some keys were not restored) or "negative".
    property string messageTone: "positive"
    property string opId: ""
    property var callId: 0
    property int progressDone: 0
    property int progressTotal: 0
    // Some selected key can be restored (the backend marks those it cannot).
    readonly property bool selectionRestorable: !!model && model.selectedCount > 0
                                                && model.selectedRows().some(r => r.restoreBlocked === "")

    readonly property var defaultWidths: ({
        deletedWidth: Kirigami.Units.gridUnit * 9,
        lastSizeWidth: Kirigami.Units.gridUnit * 6,
        versionsWidth: Kirigami.Units.gridUnit * 4
    })
    property real deletedWidth: defaultWidths.deletedWidth
    property real lastSizeWidth: defaultWidths.lastSizeWidth
    property real versionsWidth: defaultWidths.versionsWidth

    Settings {
        category: "DeletedTable"
        property alias deletedWidth: root.deletedWidth
        property alias lastSizeWidth: root.lastSizeWidth
        property alias versionsWidth: root.versionsWidth
    }

    component Grip: ColumnHandle {
        target: root
        defaultWidth: root.defaultWidths[key]
        gap: Kirigami.Units.smallSpacing
    }

    padding: 0
    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false
    background: Rectangle { color: Kirigami.Theme.backgroundColor }

    function restoreSelected() {
        const keys = model.selectedRows().map(r => r.key)
        if (keys.length === 0)
            return
        busy = true
        message = ""
        opId = "restore-" + Date.now()
        progressDone = 0
        progressTotal = keys.length
        callId = Api.objectRestore({ connectionId: connectionId, bucket: bucket, keys: keys, opId: opId }, (r, err) => {
            busy = false
            if (err && err.kind === "canceled") {
                message = i18n("Stopped. Objects restored before that stay restored.")
                messageTone = "positive"
                root.changed()
                return
            }
            if (err) {
                message = BackendTexts.errorText(err)
                messageTone = "negative"
                return
            }
            const parts = [i18np("%1 object restored.", "%1 objects restored.", r.restored)]
            const skipped = {}
            for (const s of r.skipped)
                skipped[s.reason] = (skipped[s.reason] || 0) + 1
            for (const reason in skipped)
                parts.push(BackendTexts.restoreSkipped(reason, skipped[reason])
                           || i18np("%1 was not restored.", "%1 were not restored.", skipped[reason]))
            if (r.errors.length > 0)
                parts.push(i18np("%1 failed: %2", "%1 failed, e.g. %2", r.errors.length, r.errors[0].key + " — " + r.errors[0].message))
            message = parts.join(" ")
            messageTone = r.errors.length > 0 ? "negative" : r.skipped.length > 0 ? "warning" : "positive"
            root.changed()
        })
    }

    Connections {
        target: Backend
        function onNotificationReceived(method, params) {
            if (method === "operation.progress" && params.opId === root.opId) {
                root.progressDone = params.done
                root.progressTotal = params.total
            }
        }
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        MessageBanner {
            tone: "info"
            text: i18n("These objects are hidden by a delete marker, but their versions are still stored (and billed). “Restore” removes the marker: the object reappears in the bucket, no data is copied.")
            Layout.fillWidth: true
            Layout.topMargin: Tokens.spacingXLarge
            Layout.leftMargin: Tokens.spacingXLarge
            Layout.rightMargin: Tokens.spacingXLarge
            Layout.bottomMargin: Tokens.spacing
        }

        Item {
            visible: root.message !== ""
            implicitHeight: resultBanner.implicitHeight
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.spacingXLarge
            Layout.rightMargin: Tokens.spacingXLarge
            Layout.bottomMargin: Tokens.spacing
            onVisibleChanged: if (!visible) root.message = ""

            MessageBanner {
                id: resultBanner
                width: parent.width
                tone: root.messageTone
                text: root.message
                rightPadding: Tokens.bannerPaddingH + closeButton.width
            }
            QQC2.ToolButton {
                id: closeButton
                anchors { top: parent.top; right: parent.right }
                icon.name: "dialog-close"
                display: QQC2.AbstractButton.IconOnly
                implicitWidth: Tokens.controlHeightSmall
                implicitHeight: Tokens.controlHeightSmall
                QQC2.ToolTip.text: i18nc("@action:button", "Close")
                QQC2.ToolTip.visible: hovered
                onClicked: root.message = ""
            }
        }

        RowLayout {
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.spacingXLarge
            Layout.rightMargin: Tokens.spacingXLarge
            Layout.topMargin: Tokens.spacing
            Layout.bottomMargin: Tokens.spacing
            spacing: Tokens.spacing
            QQC2.CheckBox {
                objectName: "selectAllDeleted"
                text: i18n("Selected: %1", root.model ? root.model.selectedCount : 0)
                tristate: true
                checkState: !root.model || root.model.selectedCount === 0 ? Qt.Unchecked
                          : root.model.selectedCount === root.model.count ? Qt.Checked : Qt.PartiallyChecked
                nextCheckState: () => {
                    if (root.model.selectedCount === root.model.count)
                        root.model.clearSelection()
                    else
                        root.model.selectAll()
                    return checkState
                }
            }
            Item { Layout.fillWidth: true }
            ThinProgress {
                visible: root.busy
                from: 0
                to: Math.max(1, root.progressTotal)
                value: root.progressDone
                Layout.preferredWidth: Kirigami.Units.gridUnit * 6
            }
            QQC2.Button {
                objectName: "stopRestore"
                visible: root.busy
                text: i18nc("@action:button", "Stop")
                icon.name: "dialog-cancel"
                implicitHeight: Tokens.controlHeight
                onClicked: Backend.cancel(root.callId)
            }
            QQC2.Button {
                text: i18nc("@action:button", "Download Latest Versions…")
                icon.name: "cloud-download"
                implicitHeight: Tokens.controlHeight
                enabled: root.model && root.model.selectedCount > 0
                onClicked: {
                    downloadDialog.connectionId = root.connectionId
                    downloadDialog.bucket = root.bucket
                    downloadDialog.items = root.model.selectedRows().filter(r => r.versionCount > 0)
                                                     .map(r => ({ key: r.key, versionId: r.lastVersionId }))
                    downloadDialog.open()
                }
            }
            AccentButton {
                objectName: "restoreSelected"
                text: i18nc("@action:button", "Restore Selected")
                icon.name: "edit-undo"
                enabled: !root.busy && root.selectionRestorable && root.writesRefused === ""
                readonly property string why: root.writesRefused !== "" ? root.writesRefused
                                            : root.model && root.model.selectedCount > 0 && !root.selectionRestorable ? BackendTexts.detail("noVersions")
                                            : ""
                QQC2.ToolTip.text: why
                QQC2.ToolTip.visible: hovered && why !== ""
                onClicked: root.restoreSelected()
            }
        }
        Kirigami.Separator { Layout.fillWidth: true }

        QQC2.ScrollView {
            Layout.fillWidth: true
            Layout.fillHeight: true

            ListView {
                id: list
                objectName: "deletedList"
                model: root.model
                clip: true
                activeFocusOnTab: true
                currentIndex: root.model ? root.model.currentRow : -1
                onAtYEndChanged: if (atYEnd && root.model.hasMore && !root.model.loading) root.model.loadMore()

                Keys.onSpacePressed: if (currentIndex >= 0) root.model.select(currentIndex, S3ObjectModel.Toggle)
                Keys.onUpPressed: if (currentIndex > 0) { root.model.setCurrent(currentIndex - 1); root.keySelected(root.model.get(currentIndex).key) }
                Keys.onDownPressed: if (currentIndex < count - 1) { root.model.setCurrent(currentIndex + 1); root.keySelected(root.model.get(currentIndex).key) }

                header: RowLayout {
                    width: list.width
                    height: implicitHeight + Tokens.spacing
                    spacing: Kirigami.Units.smallSpacing
                    Item { Layout.preferredWidth: Tokens.spacingXLarge + Kirigami.Units.gridUnit * 2 }
                    ColumnTitle { id: keyTitle; text: i18nc("@title:column", "Key"); Layout.fillWidth: true }
                    ColumnTitle {
                        text: i18nc("@title:column", "Deleted")
                        Layout.preferredWidth: root.deletedWidth
                        Grip { key: "deletedWidth"; room: keyTitle.width - Kirigami.Units.gridUnit * 6 }
                    }
                    ColumnTitle {
                        text: i18nc("@title:column", "Last version")
                        Layout.preferredWidth: root.lastSizeWidth
                        horizontalAlignment: Text.AlignRight
                        Grip { key: "lastSizeWidth"; room: keyTitle.width - Kirigami.Units.gridUnit * 6 }
                    }
                    ColumnTitle {
                        text: i18nc("@title:column", "Versions")
                        Layout.preferredWidth: root.versionsWidth
                        horizontalAlignment: Text.AlignRight
                        rightPadding: Tokens.spacingXLarge
                        Grip { key: "versionsWidth"; room: keyTitle.width - Kirigami.Units.gridUnit * 6 }
                    }
                }

                delegate: QQC2.ItemDelegate {
                    id: row
                    required property int index
                    required property string key
                    required property var deletedAt
                    required property var lastSize
                    required property var versionCount
                    required property string restoreBlocked
                    required property bool selected

                    width: ListView.view.width
                    height: Tokens.rowHeightLarge
                    topPadding: 0
                    bottomPadding: 0
                    leftPadding: Tokens.spacingXLarge
                    rightPadding: 0
                    background: Rectangle {
                        color: row.ListView.isCurrentItem ? Tokens.toneBackground(row.Kirigami.Theme, "accent")
                             : row.hovered ? Tokens.subtleBackground(row.Kirigami.Theme) : "transparent"
                        Kirigami.Separator {
                            anchors { left: parent.left; right: parent.right; bottom: parent.bottom }
                            opacity: 0.5
                        }
                    }
                    onClicked: {
                        list.forceActiveFocus()
                        root.model.setCurrent(index)
                        root.keySelected(key)
                    }

                    contentItem: RowLayout {
                        spacing: Kirigami.Units.smallSpacing
                        QQC2.CheckBox {
                            checked: row.selected
                            onToggled: root.model.select(row.index, S3ObjectModel.Toggle)
                            Layout.preferredWidth: Kirigami.Units.gridUnit * 2
                            QQC2.ToolTip.text: i18n("Select %1", row.key)
                        }
                        QQC2.Label {
                            text: row.key
                            font: Tokens.monoFont
                            elide: Text.ElideMiddle
                            Layout.fillWidth: true
                        }
                        Badge {
                            objectName: "restoreBlocked"
                            visible: row.restoreBlocked !== ""
                            text: i18nc("@info:status", "Cannot be restored")
                            tone: "warning"
                            QQC2.ToolTip.text: BackendTexts.detail(row.restoreBlocked)
                            QQC2.ToolTip.visible: blockedHover.hovered
                            HoverHandler { id: blockedHover }
                        }
                        QQC2.Label {
                            text: Format.dateTime(row.deletedAt)
                            color: Tokens.secondaryText(Kirigami.Theme)
                            Layout.preferredWidth: root.deletedWidth
                        }
                        QQC2.Label {
                            text: row.versionCount > 0 ? Format.size(row.lastSize) : "—"
                            horizontalAlignment: Text.AlignRight
                            Layout.preferredWidth: root.lastSizeWidth
                        }
                        QQC2.Label {
                            text: row.versionCount
                            horizontalAlignment: Text.AlignRight
                            Layout.preferredWidth: root.versionsWidth
                            rightPadding: Tokens.spacingXLarge
                        }
                    }
                }

                QQC2.BusyIndicator {
                    anchors.horizontalCenter: parent.horizontalCenter
                    anchors.bottom: parent.bottom
                    running: root.model && root.model.loading && list.count > 0
                    visible: running
                }

                Kirigami.PlaceholderMessage {
                    anchors.centerIn: parent
                    width: parent.width - Kirigami.Units.gridUnit * 4
                    visible: list.count === 0 && root.model && !root.model.loading
                    icon.name: root.model && root.model.errorString !== "" ? "dialog-error" : "checkmark"
                    text: root.model && root.model.errorString !== "" ? i18n("Cannot list deleted objects") : i18n("No deleted objects here")
                    explanation: root.model && root.model.errorString !== "" ? root.model.errorString
                                 : i18n("Objects deleted in a versioned bucket show up here and can be restored.")
                }
                QQC2.BusyIndicator {
                    anchors.centerIn: parent
                    running: list.count === 0 && root.model && root.model.loading
                    visible: running
                }
            }
        }
    }

    FolderDialog {
        id: downloadDialog
        title: i18nc("@title:window", "Download Latest Versions To")
        property string connectionId
        property string bucket
        property var items: []
        onAccepted: Transfers.downloadVersions(connectionId, bucket, items, selectedFolder)
    }
}
