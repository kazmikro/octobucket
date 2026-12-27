// SPDX-License-Identifier: Apache-2.0
// Secondary text: descriptions under titles, notes next to buttons, table captions.
import QtQuick
import QtQuick.Controls as QQC2
import org.kde.kirigami as Kirigami

QQC2.Label {
    property bool mono: false

    font: mono ? Tokens.monoFont : Tokens.smallFont
    color: Tokens.secondaryText(Kirigami.Theme)
    wrapMode: Text.Wrap
}
