// SPDX-License-Identifier: Apache-2.0
// Bottom strip with a note on the left and buttons on the right: dialog
// footers, the action strip of a card, the run bar of a job.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami

QQC2.Control {
    id: bar

    property string note: ""
    // Grey window strip (dialogs) or a faint shade of the surrounding card.
    property bool subtle: false
    property bool topBorder: true
    property int radius: 0
    // Buttons at the left edge, before the note.
    property alias leading: leadingRow.data
    // Buttons, right-aligned in the given order.
    default property alias buttons: trailingRow.data

    Kirigami.Theme.colorSet: subtle ? Kirigami.Theme.View : Kirigami.Theme.Window
    Kirigami.Theme.inherit: false

    leftPadding: subtle ? Tokens.cardPadding : Tokens.dialogPaddingH
    rightPadding: leftPadding
    topPadding: subtle ? Tokens.bannerPaddingV : Tokens.spacingLarge
    bottomPadding: topPadding

    background: Rectangle {
        color: bar.subtle ? Tokens.subtleBackground(bar.Kirigami.Theme) : bar.Kirigami.Theme.backgroundColor
        radius: bar.radius

        // Square off the top corners: only the bottom ones meet the frame.
        Rectangle {
            visible: bar.radius > 0
            width: parent.width
            height: bar.radius
            color: parent.color
        }
        Rectangle {
            visible: bar.topBorder
            width: parent.width
            height: 1
            color: Tokens.separatorColor(bar.Kirigami.Theme)
        }
    }

    // Spacing by margins: an empty leading row (or one holding only a
    // Repeater) must not add a gap.
    contentItem: RowLayout {
        spacing: 0

        RowLayout {
            id: leadingRow
            spacing: Tokens.spacing
            Layout.rightMargin: implicitWidth > 0 ? Tokens.bannerPaddingV : 0
        }
        HintLabel {
            visible: bar.note !== ""
            text: bar.note
            Layout.fillWidth: true
            Layout.rightMargin: Tokens.bannerPaddingV
        }
        Item {
            visible: bar.note === ""
            Layout.fillWidth: true
        }
        RowLayout {
            id: trailingRow
            spacing: Tokens.bannerPaddingV
        }
    }
}
