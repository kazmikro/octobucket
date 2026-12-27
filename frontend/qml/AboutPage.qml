// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app

Kirigami.ScrollablePage {
    id: page

    title: i18nc("@title", "About Octobucket")
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None
    Kirigami.Theme.colorSet: Kirigami.Theme.Window
    Kirigami.Theme.inherit: false
    leftPadding: Tokens.pageMarginLarge
    rightPadding: Tokens.pageMarginLarge
    topPadding: Tokens.pageMarginLarge
    bottomPadding: Tokens.pageMarginLarge

    header: PageHeader {
        title: page.title
    }

    ColumnLayout {
        spacing: 0

        Card {
            objectName: "aboutCard"
            Layout.alignment: Qt.AlignHCenter
            Layout.fillWidth: true
            Layout.maximumWidth: Tokens.px(440)

            ColumnLayout {
                Layout.fillWidth: true
                spacing: Tokens.spacing

                Kirigami.Icon {
                    source: Qt.resolvedUrl("../data/octobucket.svg")
                    isMask: false
                    implicitWidth: Tokens.px(128)
                    implicitHeight: Tokens.px(120)
                    Layout.alignment: Qt.AlignHCenter
                }
                QQC2.Label {
                    text: i18nc("@title:window", "Octobucket")
                    font: Tokens.headingLargeFont
                    Layout.alignment: Qt.AlignHCenter
                    Accessible.role: Accessible.Heading
                }
                QQC2.Label {
                    text: i18n("S3 storage manager")
                    color: Tokens.secondaryText(Kirigami.Theme)
                    horizontalAlignment: Text.AlignHCenter
                    wrapMode: Text.Wrap
                    Layout.fillWidth: true
                }
            }

            Kirigami.Separator { Layout.fillWidth: true }

            PropertyGrid {
                objectName: "aboutVersions"
                Layout.fillWidth: true
                small: false
                model: [
                    { label: i18n("Application:"), value: Qt.application.version },
                    { label: i18n("Backend:"), value: Backend.ready ? Backend.version : i18n("not running") },
                    { label: i18n("Protocol:"), value: Backend.protocolVersion }
                ]
            }

            Kirigami.Separator { Layout.fillWidth: true }

            HintLabel {
                text: i18n("Go, rclone, Qt 6 and a lot of tentacles.")
                horizontalAlignment: Text.AlignHCenter
                Layout.fillWidth: true
            }
        }
    }
}
