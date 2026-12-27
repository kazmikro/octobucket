// SPDX-License-Identifier: Apache-2.0
// "All versions" view of one folder: sub-folders, then every version of each
// object (newest first). Selecting a row shows that key's history.
import QtCore
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format

QQC2.Pane {
    id: root

    property S3VersionModel model
    signal folderActivated(string prefix)
    signal keySelected(string key)

    padding: 0
    Kirigami.Theme.colorSet: Kirigami.Theme.View
    Kirigami.Theme.inherit: false
    background: Rectangle { color: Kirigami.Theme.backgroundColor }

    readonly property var defaultWidths: ({
        versionWidth: Kirigami.Units.gridUnit * 8,
        sizeWidth: Kirigami.Units.gridUnit * 5,
        dateWidth: Kirigami.Units.gridUnit * 9
    })
    property real versionWidth: defaultWidths.versionWidth
    property real sizeWidth: defaultWidths.sizeWidth
    property real dateWidth: defaultWidths.dateWidth

    Settings {
        category: "VersionTable"
        property alias versionWidth: root.versionWidth
        property alias sizeWidth: root.sizeWidth
        property alias dateWidth: root.dateWidth
    }

    component Grip: ColumnHandle {
        target: root
        defaultWidth: root.defaultWidths[key]
        room: nameTitle.width - Kirigami.Units.gridUnit * 6
        gap: Kirigami.Units.smallSpacing
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        RowLayout {
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.spacingXLarge
            Layout.rightMargin: Tokens.spacingXLarge
            Layout.topMargin: Tokens.spacingSmall
            Layout.bottomMargin: Tokens.spacingSmall
            spacing: Kirigami.Units.smallSpacing
            Item { Layout.preferredWidth: Kirigami.Units.iconSizes.small }
            ColumnTitle { id: nameTitle; text: i18nc("@title:column", "Name"); Layout.fillWidth: true }
            ColumnTitle {
                text: i18nc("@title:column", "Version")
                Layout.preferredWidth: root.versionWidth
                Grip { key: "versionWidth" }
            }
            ColumnTitle {
                text: i18nc("@title:column", "Size")
                horizontalAlignment: Text.AlignRight
                Layout.preferredWidth: root.sizeWidth
                Grip { key: "sizeWidth" }
            }
            ColumnTitle {
                text: i18nc("@title:column", "Modified")
                Layout.preferredWidth: root.dateWidth
                Layout.leftMargin: Kirigami.Units.largeSpacing
                Grip { key: "dateWidth"; gap: Kirigami.Units.smallSpacing + Kirigami.Units.largeSpacing }
            }
        }
        Kirigami.Separator { Layout.fillWidth: true }

        QQC2.ScrollView {
            Layout.fillWidth: true
            Layout.fillHeight: true

            ListView {
                id: list
                objectName: "versionList"
                model: root.model
                clip: true
                activeFocusOnTab: true
                currentIndex: root.model ? root.model.currentRow : -1
                onAtYEndChanged: if (atYEnd && root.model.hasMore && !root.model.loading) root.model.loadMore()

                Keys.onUpPressed: if (currentIndex > 0) activate(currentIndex - 1)
                Keys.onDownPressed: if (currentIndex < count - 1) activate(currentIndex + 1)

                function activate(row) {
                    root.model.select(row, S3ObjectModel.Replace)
                    const r = root.model.get(row)
                    if (!r.isFolder)
                        root.keySelected(r.key)
                    positionViewAtIndex(row, ListView.Contain)
                }


                delegate: QQC2.ItemDelegate {
                    id: row
                    required property int index
                    required property string key
                    required property string name
                    required property bool isFolder
                    required property var versionId
                    required property var isLatest
                    required property var isDeleteMarker
                    required property var size
                    required property var lastModified
                    required property bool selected
                    // First row of a key shows its name; older versions are indented.
                    readonly property bool firstOfKey: index === 0 || root.model.get(index - 1).key !== key

                    width: ListView.view.width
                    height: Tokens.rowHeight
                    topPadding: 0
                    bottomPadding: 0
                    leftPadding: Tokens.spacingXLarge
                    rightPadding: Tokens.spacingXLarge
                    background: Rectangle {
                        color: row.selected ? Tokens.toneBackground(row.Kirigami.Theme, "accent")
                             : row.hovered ? Tokens.subtleBackground(row.Kirigami.Theme) : "transparent"
                        Kirigami.Separator {
                            anchors { left: parent.left; right: parent.right; bottom: parent.bottom }
                            opacity: 0.5
                        }
                    }
                    onClicked: {
                        list.forceActiveFocus()
                        if (isFolder && Qt.styleHints.singleClickActivation)
                            root.folderActivated(key)
                        else
                            list.activate(index)
                    }
                    onDoubleClicked: if (isFolder && !Qt.styleHints.singleClickActivation) root.folderActivated(key)

                    contentItem: RowLayout {
                        spacing: Kirigami.Units.smallSpacing
                        RowLayout {
                            spacing: Kirigami.Units.smallSpacing
                            Layout.fillWidth: true
                            Layout.minimumWidth: Kirigami.Units.gridUnit * 6
                            Kirigami.Icon {
                                source: row.isFolder ? "folder" : row.isDeleteMarker ? "edit-delete" : "text-x-generic"
                                implicitWidth: Kirigami.Units.iconSizes.small
                                implicitHeight: implicitWidth
                                opacity: row.isFolder || row.firstOfKey ? 1 : 0.4
                            }
                            QQC2.Label {
                                text: row.isFolder || row.firstOfKey ? row.name : ""
                                elide: Text.ElideMiddle
                                font.weight: row.selected ? Font.DemiBold : Font.Normal
                                // Not stretched, so the badge sits next to the name
                                // while the columns on the right stay aligned.
                                Layout.fillWidth: false
                            }
                            Badge {
                                visible: !row.isFolder && (row.isLatest || row.isDeleteMarker)
                                text: row.isDeleteMarker ? i18n("Delete marker") : i18n("Current")
                                tone: row.isDeleteMarker ? "negative" : "positive"
                            }
                            Item { Layout.fillWidth: true }
                        }
                        QQC2.Label {
                            text: row.isFolder ? "" : row.versionId || ""
                            font: Tokens.monoSmallFont
                            color: Tokens.secondaryText(Kirigami.Theme)
                            elide: Text.ElideMiddle
                            Layout.preferredWidth: root.versionWidth
                        }
                        QQC2.Label {
                            Layout.preferredWidth: root.sizeWidth
                            horizontalAlignment: Text.AlignRight
                            text: row.isFolder || row.isDeleteMarker ? "—" : Format.size(row.size)
                        }
                        QQC2.Label {
                            Layout.preferredWidth: root.dateWidth
                            Layout.leftMargin: Kirigami.Units.largeSpacing
                            text: row.isFolder ? "—" : Format.dateTime(row.lastModified)
                            color: Tokens.secondaryText(Kirigami.Theme)
                            elide: Text.ElideRight
                        }
                    }
                }

                Kirigami.PlaceholderMessage {
                    anchors.centerIn: parent
                    width: parent.width - Kirigami.Units.gridUnit * 4
                    visible: list.count === 0 && root.model && !root.model.loading
                    icon.name: root.model && root.model.errorString !== "" ? "dialog-error" : "view-history"
                    text: root.model && root.model.errorString !== "" ? i18n("Cannot list versions") : i18n("No versions here")
                    explanation: root.model ? root.model.errorString : ""
                }
                QQC2.BusyIndicator {
                    anchors.centerIn: parent
                    running: list.count === 0 && root.model && root.model.loading
                    visible: running
                }
            }
        }
    }
}
