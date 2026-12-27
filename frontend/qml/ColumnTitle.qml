// SPDX-License-Identifier: Apache-2.0
// Header label of a list column.
import QtQuick
import QtQuick.Controls as QQC2
import org.kde.kirigami as Kirigami

QQC2.Label {
    color: Tokens.secondaryText(Kirigami.Theme)
    font: Qt.font({ family: Tokens.smallFont.family, pointSize: Tokens.smallFont.pointSize, weight: Font.Medium })
    elide: Text.ElideRight
    topPadding: Kirigami.Units.smallSpacing
    bottomPadding: Kirigami.Units.smallSpacing
}
