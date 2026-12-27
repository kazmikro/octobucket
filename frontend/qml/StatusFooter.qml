// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format

QQC2.Control {
    id: footer

    property string connectionName
    // The connection's summary (connection.list): its endpoint's host or region.
    property string connectionSummary

    Kirigami.Theme.colorSet: Kirigami.Theme.Header
    Kirigami.Theme.inherit: false

    leftPadding: Tokens.spacingLarge
    rightPadding: Tokens.spacingLarge
    topPadding: Tokens.spacingMedium + 1
    bottomPadding: Tokens.spacingMedium
    font: Tokens.smallFont

    background: Rectangle {
        color: Kirigami.Theme.backgroundColor
        Rectangle {
            anchors.left: parent.left
            anchors.right: parent.right
            anchors.top: parent.top
            height: 1
            color: Tokens.frameColor(Kirigami.Theme)
        }
    }

    contentItem: RowLayout {
        spacing: Tokens.spacingXLarge

        RowLayout {
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            StatusDot {
                tone: Backend.ready ? "positive" : Backend.stateName === "failed" ? "negative" : "warning"
            }
            QQC2.Label {
                objectName: "backendStatusLabel"
                text: !Backend.ready ? i18n("Backend: %1", Backend.stateName)
                      : footer.connectionName !== "" ? footer.connectionName + (footer.connectionSummary ? " · " + footer.connectionSummary : "")
                      : i18n("Ready")
                font: Tokens.smallFont
                color: Tokens.secondaryText(Kirigami.Theme)
                elide: Text.ElideRight
                Layout.fillWidth: true
                Layout.minimumWidth: Kirigami.Units.gridUnit * 4
            }
        }

        QQC2.Label {
            objectName: "transferSummary"
            visible: Transfers.activeCount > 0 || Transfers.failedCount > 0
            text: (Transfers.activeCount > 0
                   ? i18np("Transfers: %1 active", "Transfers: %1 active", Transfers.activeCount)
                     + (Transfers.bytesPerSecond > 0 ? " · " + Format.size(Transfers.bytesPerSecond) + "/s" : "")
                   : "")
                  + (Transfers.failedCount > 0 ? (Transfers.activeCount > 0 ? " · " : "") + i18np("%1 failed", "%1 failed", Transfers.failedCount) : "")
            font: Tokens.smallFont
            color: Transfers.failedCount > 0 ? Kirigami.Theme.negativeTextColor : Tokens.secondaryText(Kirigami.Theme)
        }
        ThinProgress {
            visible: Transfers.activeCount > 0
            value: Transfers.progress
        }
        Kirigami.LinkButton {
            objectName: "syncStatus"
            visible: Jobs.runningCount > 0
            text: i18np("Sync: %1 running", "Sync: %1 running", Jobs.runningCount)
            font: Tokens.smallFont
            onClicked: applicationWindow().showSync(null)
        }
        Kirigami.LinkButton {
            text: i18nc("@action:button", "All Transfers")
            visible: Transfers.count > 0
            font: Tokens.smallFont
            onClicked: applicationWindow().showTransfers()
        }
    }
}
