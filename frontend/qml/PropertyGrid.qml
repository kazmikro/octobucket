// SPDX-License-Identifier: Apache-2.0
// Key-value list of a properties panel or a summary ("Size  1.82 GB").
pragma ComponentBehavior: Bound
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

GridLayout {
    id: grid

    // [{label, value, mono?, visible?, objectName?, color?}]; rows with visible: false are left out.
    property var model: []
    // 12 px (side panels, the mockup's default) or the normal size.
    property bool small: true

    readonly property var shownRows: model.filter(r => r && r.visible !== false)

    columns: 2
    columnSpacing: Tokens.spacingLarge
    rowSpacing: Tokens.spacingMedium

    Repeater {
        model: grid.shownRows
        delegate: QQC2.Label {
            required property var modelData
            required property int index
            Layout.row: index
            Layout.column: 0
            Layout.alignment: Qt.AlignTop | Qt.AlignLeft
            text: modelData.label
            font: grid.small ? Tokens.smallFont : Tokens.defaultFont
            color: Tokens.secondaryText(Kirigami.Theme)
        }
    }
    Repeater {
        model: grid.shownRows
        delegate: QQC2.Label {
            required property var modelData
            required property int index
            objectName: modelData.objectName || ""
            Layout.row: index
            Layout.column: 1
            Layout.fillWidth: true
            text: modelData.value === undefined || modelData.value === null ? "" : String(modelData.value)
            font: modelData.mono ? Tokens.monoFont : grid.small ? Tokens.smallFont : Tokens.defaultFont
            color: modelData.color || Kirigami.Theme.textColor
            wrapMode: modelData.mono ? Text.WrapAnywhere : Text.Wrap
        }
    }
}
