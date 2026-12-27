// SPDX-License-Identifier: Apache-2.0
// Coloured state dot of a connection, job or version.
import QtQuick
import org.kde.kirigami as Kirigami

Rectangle {
    id: dot

    // "neutral" | "info" | "accent" | "positive" | "warning" | "negative"
    property string tone: "neutral"
    // A ring instead of a filled dot (the current delete marker on a timeline).
    property bool hollow: false
    property int size: Tokens.dotSize

    implicitWidth: size
    implicitHeight: size
    radius: width / 2
    color: hollow ? Kirigami.Theme.backgroundColor : Tokens.toneColor(Kirigami.Theme, tone)
    border.width: hollow ? Math.max(2, Math.round(size / 6)) : 0
    border.color: Tokens.toneColor(Kirigami.Theme, tone)
}
