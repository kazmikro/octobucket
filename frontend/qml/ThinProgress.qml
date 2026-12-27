// SPDX-License-Identifier: Apache-2.0
// The progress bar of the whole app (the mockup's flat rounded line). Used
// instead of QQC2.ProgressBar: Breeze's ProgressBar anchors Repeater delegates
// to their parent and logs "Cannot read property 'top' of null" whenever one is
// destroyed (closing a dialog, leaving a page).
import QtQuick
import QtQuick.Templates as T
import org.kde.kirigami as Kirigami

T.ProgressBar {
    id: bar

    // 4 sync job rows, 6 status footer and list rows, 8 dialogs, 10 the sync run.
    property real thickness: 6

    from: 0
    to: 1
    implicitHeight: thickness
    implicitWidth: Tokens.px(160)
    Accessible.role: Accessible.ProgressBar

    background: Rectangle {
        implicitHeight: bar.thickness
        radius: height / 2
        color: Tokens.frameColor(bar.Kirigami.Theme)
    }
    contentItem: Item {
        implicitHeight: bar.thickness
        clip: true
        Rectangle {
            id: fill
            height: parent.height
            radius: height / 2
            color: bar.Kirigami.Theme.highlightColor
            width: bar.indeterminate ? parent.width * 0.3 : parent.width * bar.visualPosition
            x: 0

            NumberAnimation on x {
                running: bar.indeterminate && bar.visible
                from: -fill.width
                to: bar.availableWidth
                duration: 1400
                loops: Animation.Infinite
                onStopped: fill.x = 0
            }
        }
    }
}
