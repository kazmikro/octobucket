// SPDX-License-Identifier: Apache-2.0
// What an upload or a folder download left out, each with the backend's reason.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

AppDialog {
    id: dialog

    // One "name — why" line per entry, as the backend reported them
    property var lines: []
    property bool truncated: false

    preferredWidth: Kirigami.Units.gridUnit * 32
    cancelText: i18nc("@action:button", "Close")

    ColumnLayout {
        spacing: Tokens.spacing

        QQC2.Label {
            objectName: "skippedPaths"
            Layout.fillWidth: true
            wrapMode: Text.WrapAnywhere
            textFormat: Text.PlainText
            Layout.preferredWidth: 1
            font: Tokens.monoFont
            text: dialog.lines.join("\n") + (dialog.truncated ? "\n…" : "")
        }
    }
}
