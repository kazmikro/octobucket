// SPDX-License-Identifier: Apache-2.0
// A plain button with its own content (two lines, an icon and a path). Its
// own background: the desktop style's one paints the button's text itself,
// which would show twice next to a custom contentItem.
import QtQuick
import QtQuick.Controls as QQC2
import org.kde.kirigami as Kirigami

QQC2.Button {
    id: button

    Kirigami.Theme.colorSet: Kirigami.Theme.Button
    Kirigami.Theme.inherit: false

    implicitWidth: implicitContentWidth + leftPadding + rightPadding
    implicitHeight: Math.max(Tokens.controlHeight, implicitContentHeight + topPadding + bottomPadding)
    leftPadding: Tokens.spacingLarge
    rightPadding: Tokens.spacingLarge
    topPadding: Tokens.spacingMedium
    bottomPadding: Tokens.spacingMedium
    leftInset: 0
    rightInset: 0
    topInset: 0
    bottomInset: 0

    background: Rectangle {
        readonly property var theme: button.Kirigami.Theme
        radius: Tokens.radiusSmall
        color: button.down ? Kirigami.ColorUtils.tintWithAlpha(theme.backgroundColor, theme.highlightColor, 0.2)
             : button.hovered && button.enabled ? Kirigami.ColorUtils.tintWithAlpha(theme.backgroundColor, theme.highlightColor, 0.08)
             : theme.backgroundColor
        border.width: 1
        border.color: button.visualFocus || (button.hovered && button.enabled) ? theme.focusColor : Tokens.frameColor(theme)
    }
}
