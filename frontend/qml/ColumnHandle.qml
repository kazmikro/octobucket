// SPDX-License-Identifier: Apache-2.0
// Resize grip on the left edge of a column header. The name column fills the
// rest of the row, so the border follows the cursor only if dragging it
// resizes the column on its right: dragging left widens target[key].
// Double-click restores defaultWidth.
import QtQuick
import org.kde.kirigami as Kirigami

MouseArea {
    id: handle

    required property QtObject target
    required property string key
    required property real defaultWidth
    // How much the name column can still give up.
    required property real room
    property real minimumWidth: Kirigami.Units.gridUnit * 3
    // Space between this column and the previous one: the grip sits in its middle.
    property real gap: 0

    property real startX: 0
    property real startWidth: 0
    property real maximumWidth: 0

    x: -gap / 2 - width / 2
    width: Kirigami.Units.smallSpacing * 2
    height: parent.height
    hoverEnabled: true
    preventStealing: true
    cursorShape: Qt.SplitHCursor

    onPressed: mouse => {
        startX = mapToItem(null, mouse.x, 0).x
        startWidth = target[key]
        maximumWidth = startWidth + Math.max(0, room)
    }
    onPositionChanged: mouse => {
        if (!pressed)
            return
        const w = startWidth - (mapToItem(null, mouse.x, 0).x - startX)
        target[key] = Math.round(Math.max(minimumWidth, Math.min(maximumWidth, w)))
    }
    onDoubleClicked: target[key] = defaultWidth

    Rectangle {
        anchors.horizontalCenter: parent.horizontalCenter
        width: 1
        height: parent.height
        color: Kirigami.Theme.highlightColor
        visible: handle.containsMouse || handle.pressed
    }
}
