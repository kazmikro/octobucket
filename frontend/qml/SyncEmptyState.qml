// SPDX-License-Identifier: Apache-2.0
// Sync page without jobs (design "Синхронизация — пустое состояние").
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app

QQC2.ScrollView {
    id: root

    signal createRequested()

    contentWidth: availableWidth

    component ModeCard: QQC2.Control {
        id: card
        property string title
        property string text
        property string iconName
        Layout.fillWidth: true
        Layout.preferredWidth: Tokens.px(220)
        Layout.fillHeight: true
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        leftPadding: Tokens.cardPadding
        rightPadding: Tokens.cardPadding
        topPadding: Tokens.px(14)
        bottomPadding: Tokens.px(14)
        background: Rectangle {
            color: card.Kirigami.Theme.backgroundColor
            border.color: Tokens.frameColor(card.Kirigami.Theme)
            radius: Tokens.radius
        }
        contentItem: RowLayout {
            spacing: Tokens.spacingLarge
            Rectangle {
                Layout.alignment: Qt.AlignTop
                implicitWidth: Tokens.px(32)
                implicitHeight: implicitWidth
                radius: Tokens.radius
                color: Tokens.toneBackground(card.Kirigami.Theme, "info")
                Kirigami.Icon {
                    anchors.centerIn: parent
                    source: card.iconName
                    implicitWidth: Tokens.iconSize
                    implicitHeight: implicitWidth
                    color: card.Kirigami.Theme.linkColor
                    isMask: true
                }
            }
            ColumnLayout {
                Layout.fillWidth: true
                Layout.alignment: Qt.AlignTop
                spacing: Tokens.px(3)
                QQC2.Label {
                    text: card.title
                    font.weight: Font.DemiBold
                    wrapMode: Text.Wrap
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                }
                HintLabel {
                    text: card.text
                    lineHeight: 1.1
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                }
            }
        }
    }

    ColumnLayout {
        width: root.availableWidth
        // Centred vertically while it fits, scrolls otherwise.
        height: Math.max(implicitHeight, root.availableHeight)
        spacing: Tokens.px(32)

        Item { Layout.fillHeight: true; Layout.minimumHeight: Tokens.px(48) }

        ColumnLayout {
            Layout.alignment: Qt.AlignHCenter
            Layout.fillHeight: false
            Layout.maximumWidth: Tokens.px(520)
            Layout.leftMargin: Tokens.pageMarginLarge
            Layout.rightMargin: Tokens.pageMarginLarge
            spacing: Tokens.px(14)

            // folder ⇄ bucket illustration
            Row {
                Layout.alignment: Qt.AlignHCenter
                spacing: Tokens.spacingLarge
                Kirigami.Icon { source: "folder"; implicitWidth: Kirigami.Units.iconSizes.huge; implicitHeight: implicitWidth }
                Kirigami.Icon {
                    anchors.verticalCenter: parent.verticalCenter
                    source: "folder-sync"
                    implicitWidth: Kirigami.Units.iconSizes.medium
                    implicitHeight: implicitWidth
                    color: Kirigami.Theme.highlightColor
                }
                Kirigami.Icon { source: "folder-cloud"; implicitWidth: Kirigami.Units.iconSizes.huge; implicitHeight: implicitWidth }
            }
            QQC2.Label {
                objectName: "emptyTitle"
                Layout.alignment: Qt.AlignHCenter
                text: i18n("No sync jobs yet")
                font.pointSize: Tokens.pointSize(22)
                font.weight: Font.DemiBold
                Accessible.role: Accessible.Heading
            }
            QQC2.Label {
                Layout.fillWidth: true
                horizontalAlignment: Text.AlignHCenter
                wrapMode: Text.Wrap
                lineHeight: 1.2
                font.pointSize: Tokens.pointSize(14)
                color: Tokens.secondaryText(Kirigami.Theme)
                text: i18n("A job connects a folder on this computer with a bucket. Set it up once and run it with one click: before every run you see what is going to change.")
            }
            AccentButton {
                objectName: "emptyCreate"
                Layout.alignment: Qt.AlignHCenter
                Layout.topMargin: Tokens.spacingMedium
                implicitHeight: Tokens.rowHeightLarge
                leftPadding: Tokens.px(20)
                rightPadding: Tokens.px(20)
                font.pointSize: Tokens.pointSize(14)
                icon.name: "list-add"
                text: i18nc("@action:button", "Create Job")
                enabled: ConnectionList.count > 0
                onClicked: root.createRequested()
            }
            HintLabel {
                Layout.alignment: Qt.AlignHCenter
                text: ConnectionList.count > 0 ? i18n("or drop a folder into this window") : i18n("Add a connection first.")
            }
        }

        GridLayout {
            Layout.alignment: Qt.AlignHCenter
            Layout.fillWidth: true
            Layout.fillHeight: false
            Layout.maximumWidth: Tokens.px(820)
            Layout.leftMargin: Tokens.pageMarginLarge
            Layout.rightMargin: Tokens.pageMarginLarge
            columns: root.availableWidth > Tokens.px(760) ? 3 : 1
            columnSpacing: Tokens.spacingLarge
            rowSpacing: Tokens.spacingLarge
            ModeCard {
                iconName: "folder-sync"
                title: i18nc("@title job mode", "Sync")
                text: i18n("The bucket becomes an exact copy of the folder. Extra files in the bucket are deleted.")
            }
            ModeCard {
                iconName: "edit-copy"
                title: i18nc("@title job mode", "Copy")
                text: i18n("Adds new and updates changed files. Deletes nothing.")
            }
            ModeCard {
                iconName: "go-next"
                title: i18nc("@title job mode", "Move")
                text: i18n("Copies the files, then deletes them from the source.")
            }
        }

        Item { Layout.fillHeight: true; Layout.minimumHeight: Tokens.px(48) }
    }
}
