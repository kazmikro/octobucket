// SPDX-License-Identifier: Apache-2.0
// The small uppercase caption above a group ("CONNECTIONS", "OBJECT", "VERSIONS · 3").
import QtQuick
import QtQuick.Controls as QQC2
import org.kde.kirigami as Kirigami

QQC2.Label {
    font: Tokens.sectionFont
    color: Tokens.secondaryText(Kirigami.Theme)
    elide: Text.ElideRight
    Accessible.role: Accessible.Heading
}
