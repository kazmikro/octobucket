// SPDX-License-Identifier: Apache-2.0
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

Kirigami.Page {
    id: page

    readonly property int attentionCount: Transfers.failedCount
    readonly property int finishedCount: Math.max(0, Transfers.count - Transfers.activeCount - Transfers.failedCount)

    title: i18nc("@title", "Transfers")
    padding: 0
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None

    header: PageHeader {
        title: page.title

        QQC2.Button {
            text: i18nc("@action:intoolbar", "Clear Finished")
            icon.name: "edit-clear-history"
            implicitHeight: Tokens.controlHeight
            enabled: Transfers.count > Transfers.activeCount
            onClicked: Transfers.clearFinished()
        }
    }

    Kirigami.Theme.colorSet: Kirigami.Theme.Window
    Kirigami.Theme.inherit: false

    background: Rectangle { color: Kirigami.Theme.backgroundColor }

    component Group: ColumnLayout {
        id: group

        // "now" | "attention" | "finished"
        property string groupId
        property string heading
        property int count

        visible: count > 0
        spacing: Tokens.spacingMedium
        Layout.fillWidth: true

        SectionLabel { text: group.heading }

        Rectangle {
            Layout.fillWidth: true
            implicitHeight: rows.implicitHeight + 2
            radius: Tokens.radius
            Kirigami.Theme.colorSet: Kirigami.Theme.View
            Kirigami.Theme.inherit: false
            color: Tokens.separatorColor(Kirigami.Theme)
            border.width: 1
            border.color: Tokens.frameColor(Kirigami.Theme)

            ColumnLayout {
                id: rows
                anchors.fill: parent
                anchors.margins: 1
                spacing: 1

                Repeater {
                    model: Transfers
                    delegate: Item {
                        id: item
                        required property string transferId
                        required property string kind
                        required property string bucket
                        required property string key
                        required property string localPath
                        required property string transferState
                        required property var bytes
                        required property var total
                        required property real progress
                        required property string errorMessage
                        required property string errorDetail
                        required property bool active
                        required property bool interrupted
                        required property string waitingUntil

                        readonly property bool failed: transferState === "failed" || interrupted
                        readonly property string tone: failed ? "negative" : "info"

                        readonly property bool shown: (active ? "now" : failed ? "attention" : "finished") === group.groupId

                        visible: shown
                        Layout.fillWidth: true
                        implicitHeight: rowLoader.implicitHeight

                        Loader {
                            id: rowLoader
                            active: item.shown
                            width: parent.width
                            sourceComponent: rowComponent
                        }

                        Component {
                            id: rowComponent
                            Rectangle {
                                color: Kirigami.Theme.backgroundColor
                                implicitHeight: rowLayout.implicitHeight + 2 * Tokens.bannerPaddingV

                                RowLayout {
                                    id: rowLayout
                                    anchors.fill: parent
                                    anchors.leftMargin: Tokens.bannerPaddingH
                                    anchors.rightMargin: Tokens.bannerPaddingH
                                    anchors.topMargin: Tokens.bannerPaddingV
                                    anchors.bottomMargin: Tokens.bannerPaddingV
                                    spacing: Tokens.spacingLarge

                                    Rectangle {
                                        implicitWidth: Tokens.controlHeight
                                        implicitHeight: Tokens.controlHeight
                                        Layout.alignment: Qt.AlignTop
                                        radius: Tokens.radius
                                        color: Tokens.toneBackground(Kirigami.Theme, item.tone)
                                        Kirigami.Icon {
                                            anchors.centerIn: parent
                                            width: Tokens.iconSize
                                            height: width
                                            source: item.kind === "upload" ? "cloud-upload" : "cloud-download"
                                            color: Tokens.toneColor(Kirigami.Theme, item.tone)
                                            isMask: true
                                        }
                                    }
                                    ColumnLayout {
                                        Layout.fillWidth: true
                                        spacing: Tokens.spacingSmall

                                        QQC2.Label {
                                            Layout.fillWidth: true
                                            elide: Text.ElideMiddle
                                            font.weight: Font.Medium
                                            text: Format.baseName(item.key) || item.key
                                        }
                                        HintLabel {
                                            Layout.fillWidth: true
                                            mono: true
                                            wrapMode: Text.NoWrap
                                            elide: Text.ElideMiddle
                                            text: item.kind === "upload" ? i18n("%1 → %2/%3", item.localPath, item.bucket, item.key)
                                                                         : i18n("%1/%2 → %3", item.bucket, item.key, item.localPath)
                                        }
                                        ThinProgress {
                                            Layout.fillWidth: true
                                            visible: item.active
                                            indeterminate: item.transferState === "queued"
                                            from: 0
                                            to: 1
                                            value: item.progress
                                        }
                                        HintLabel {
                                            objectName: "transferStatus-" + item.transferId
                                            Layout.fillWidth: true
                                            color: item.failed ? Tokens.toneText(Kirigami.Theme, "negative")
                                                 : item.transferState === "running" && item.waitingUntil !== "" ? Tokens.toneText(Kirigami.Theme, "warning")
                                                 : Tokens.secondaryText(Kirigami.Theme)
                                            text: {
                                                if (item.interrupted)
                                                    return i18n("Interrupted: the backend was restarted")
                                                switch (item.transferState) {
                                                case "queued": return i18n("Waiting…")
                                                case "running": return item.waitingUntil
                                                                       ? i18n("%1 of %2 · the service asks to wait until %3", Format.size(item.bytes),
                                                                              Format.size(item.total), Format.time(item.waitingUntil))
                                                                       : i18n("%1 of %2", Format.size(item.bytes), Format.size(item.total))
                                                case "done": return i18n("Done · %1", Format.size(item.total))
                                                case "canceled": return i18n("Canceled")
                                                default: return i18n("Failed: %1", BackendTexts.errorText({ message: item.errorMessage, detail: item.errorDetail }))
                                                }
                                            }
                                        }
                                    }
                                    QQC2.ToolButton {
                                        visible: item.active
                                        Layout.alignment: Qt.AlignTop
                                        icon.name: "dialog-cancel"
                                        display: QQC2.AbstractButton.IconOnly
                                        text: i18nc("@action:button", "Cancel Transfer")
                                        implicitWidth: Tokens.controlHeightMedium
                                        implicitHeight: Tokens.controlHeightMedium
                                        QQC2.ToolTip.text: text
                                        QQC2.ToolTip.visible: hovered
                                        onClicked: Transfers.cancel(item.transferId)
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    QQC2.ScrollView {
        anchors.fill: parent
        contentWidth: availableWidth
        visible: Transfers.count > 0

        ColumnLayout {
            width: parent.width
            spacing: Tokens.spacingXLarge

            ColumnLayout {
                Layout.fillWidth: true
                Layout.margins: Tokens.pageMargin
                spacing: Tokens.spacingXLarge

                ColumnLayout {
                    visible: Transfers.activeCount > 0 || Transfers.failedCount > 0
                    spacing: Tokens.spacing
                    Layout.fillWidth: true

                    QQC2.Label {
                        font.weight: Font.Medium
                        text: {
                            const parts = []
                            if (Transfers.activeCount > 0) {
                                parts.push(i18np("%1 active", "%1 active", Transfers.activeCount))
                                parts.push(i18n("%1/s", Format.size(Transfers.bytesPerSecond)))
                            }
                            if (Transfers.failedCount > 0)
                                parts.push(i18np("%1 failed", "%1 failed", Transfers.failedCount))
                            return parts.join(" · ")
                        }
                    }
                    ThinProgress {
                        thickness: 8
                        visible: Transfers.activeCount > 0
                        Layout.fillWidth: true
                        from: 0
                        to: 1
                        value: Transfers.progress
                    }
                }

                Group { groupId: "now"; heading: i18nc("@title:group", "In progress"); count: Transfers.activeCount }
                Group { groupId: "attention"; heading: i18nc("@title:group", "Needs attention"); count: page.attentionCount }
                Group { groupId: "finished"; heading: i18nc("@title:group", "Finished"); count: page.finishedCount }
            }
        }
    }

    Kirigami.PlaceholderMessage {
        anchors.centerIn: parent
        width: parent.width - Kirigami.Units.gridUnit * 4
        visible: Transfers.count === 0
        icon.name: "folder-download"
        text: i18n("No transfers")
        explanation: i18n("Uploads and downloads started from the object browser appear here.")
    }
}
