// SPDX-License-Identifier: Apache-2.0
// Saved connections, each expandable into its bucket list.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Templates as T
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "Format.js" as Format
import "BackendTexts.js" as BackendTexts

QQC2.Pane {
    id: sidebar

    property string currentConnectionId
    property string currentBucket

    signal bucketActivated(string connectionId, string connectionName, string summary, string bucket, string versioning)
    signal versioningChanged(string connectionId, string bucket, string status)
    // Emptying by lifecycle rules was scheduled or stopped here.
    signal emptyingChanged(string connectionId, string bucket)
    signal connectionRemoved(string connectionId)
    signal errorOccurred(string message)
    // The open bucket is not in its connection's list any more.
    signal bucketGone(string connectionId, string bucket)
    // Objects dragged from the table (ObjectTable.dragData) dropped on a bucket.
    property bool objectsDropEnabled: false
    signal objectsDropped(string json, string connectionId, string bucket, bool copy)

    function handleObjectsDrop(json, connectionId, bucket, action) {
        if (json)
            objectsDropped(json, connectionId, bucket, action === Qt.CopyAction)
    }

    // Lists the buckets of a connection again, if they are shown.
    function refreshBuckets(connectionId) {
        refreshRequested(connectionId)
    }
    signal refreshRequested(string connectionId)

    // An agent (octod mcp) created or deleted a bucket.
    Connections {
        target: Backend
        function onNotificationReceived(method, params) {
            if (method === "buckets.changed")
                sidebar.refreshBuckets(params.connectionId)
        }
    }

    padding: 0
    topPadding: Tokens.spacingLarge
    Kirigami.Theme.colorSet: Kirigami.Theme.Window
    Kirigami.Theme.inherit: false
    background: Rectangle { color: Kirigami.Theme.backgroundColor }

    // Rounded row background of the sidebar: accent tint when current.
    component RowBackground: Rectangle {
        required property T.AbstractButton row
        property bool current: false
        radius: Tokens.radiusSmall
        color: {
            const t = row.Kirigami.Theme
            if (current)
                return Tokens.toneBackground(t, "accent")
            if (row.down)
                return Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, t.highlightColor, 0.2)
            if (row.hovered)
                return Kirigami.ColorUtils.tintWithAlpha(t.backgroundColor, t.highlightColor, 0.08)
            return "transparent"
        }
        border.width: row.visualFocus ? 1 : 0
        border.color: row.Kirigami.Theme.focusColor
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0

        RowLayout {
            Layout.fillWidth: true
            Layout.leftMargin: Tokens.spacing * 2
            Layout.rightMargin: Tokens.spacing
            Layout.bottomMargin: Tokens.spacingMedium
            SectionLabel {
                text: i18nc("@title sidebar section", "Connections")
                Layout.fillWidth: true
            }
            QQC2.ToolButton {
                objectName: "addConnectionButton"
                icon.name: "list-add"
                display: QQC2.AbstractButton.IconOnly
                text: i18nc("@action:button", "Add Connection")
                implicitWidth: Tokens.px(28)
                implicitHeight: Tokens.px(28)
                QQC2.ToolTip.text: text
                QQC2.ToolTip.visible: hovered
                QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                onClicked: applicationWindow().editConnection("")
            }
        }

        MessageBanner {
            id: legacyMessage
            objectName: "legacyMessage"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.margins: Tokens.spacing
            // Until closed, or until a connection is added (the backend then stops reporting it).
            property bool dismissed: false
            visible: ConnectionList.legacyIgnored && !dismissed
            tone: "info"
            showCloseButton: true
            text: i18n("Connections from an earlier version were not carried over; add them again.")
            onCloseRequested: dismissed = true
        }

        QQC2.ScrollView {
            Layout.fillWidth: true
            Layout.fillHeight: true
            QQC2.ScrollBar.horizontal.policy: QQC2.ScrollBar.AlwaysOff

            ListView {
                id: list
                objectName: "connectionList"
                model: ConnectionList
                clip: true
                spacing: Tokens.spacingSmall
                leftMargin: Tokens.spacing
                rightMargin: Tokens.spacing
                bottomMargin: Tokens.spacing

                Kirigami.PlaceholderMessage {
                    anchors.centerIn: parent
                    width: parent.width - Kirigami.Units.gridUnit * 2
                    visible: list.count === 0 && Backend.ready && !ConnectionList.loading
                    icon.name: "network-server"
                    text: i18n("No connections")
                    helpfulAction: Kirigami.Action {
                        text: i18nc("@action:button", "Add Connection…")
                        icon.name: "list-add"
                        onTriggered: applicationWindow().editConnection("")
                    }
                }

                delegate: ColumnLayout {
                    id: conn
                    required property var model
                    readonly property string connId: model.id
                    readonly property string name: model.name
                    // Tells connections apart (an endpoint's host, a region): no words to translate.
                    readonly property string summary: model.summary
                    // The provider's matrix: no request to the server.
                    readonly property var profile: Profiles.get(connId, "")
                    // Listing waits for the profile: a kind without buckets would answer with an error.
                    readonly property string addressing: Profiles.addressing(profile)
                    readonly property bool bucketsAvailable: addressing === "buckets"
                    // Without buckets but with the browser: the connection itself opens.
                    readonly property bool filesAvailable: addressing === "paths"
                    // Neither: the reason of "buckets" is shown instead.
                    readonly property bool nothingToBrowse: addressing === "none"
                    readonly property bool versioningAvailable: Profiles.available(profile, "versioning")
                    readonly property bool canSuspend: Profiles.params(profile, "versioning").canSuspend !== false
                    property bool expanded: connId === sidebar.currentConnectionId || list.count === 1

                    width: ListView.view.width - ListView.view.leftMargin - ListView.view.rightMargin
                    spacing: Tokens.spacingTiny

                    BucketModel {
                        id: buckets
                        connectionId: conn.expanded && conn.bucketsAvailable ? conn.connId : ""
                        onErrorChanged: if (errorString !== "") sidebar.errorOccurred(i18n("%1: %2", conn.name, errorString))
                        onLoaded: {
                            const open = sidebar.currentBucket
                            if (errorString === "" && conn.connId === sidebar.currentConnectionId && open !== ""
                                    && indexOf("name", open) < 0)
                                sidebar.bucketGone(conn.connId, open)
                        }
                    }

                    Connections {
                        target: sidebar
                        function onRefreshRequested(connectionId) {
                            if (connectionId === conn.connId && buckets.connectionId !== "")
                                buckets.relist()
                        }
                    }

                    QQC2.ItemDelegate {
                        id: connRow
                        objectName: "connection-" + conn.name
                        Layout.fillWidth: true
                        implicitHeight: Tokens.rowHeight
                        leftPadding: Tokens.spacingSmall
                        rightPadding: Tokens.spacingSmall
                        topPadding: 0
                        bottomPadding: 0
                        highlighted: conn.filesAvailable && conn.connId === sidebar.currentConnectionId
                                     && sidebar.currentBucket === ""
                        background: RowBackground { row: connRow; current: connRow.highlighted }
                        onClicked: {
                            if (conn.filesAvailable)
                                sidebar.bucketActivated(conn.connId, conn.name, conn.summary, "", "")
                            else
                                conn.expanded = !conn.expanded
                        }
                        contentItem: RowLayout {
                            spacing: Tokens.spacingSmall
                            Kirigami.Icon {
                                source: conn.expanded ? "arrow-down" : "arrow-right"
                                // A connection without buckets has nothing to expand.
                                opacity: conn.filesAvailable ? 0 : 0.7
                                implicitWidth: Tokens.px(12)
                                implicitHeight: implicitWidth
                            }
                            Kirigami.Icon {
                                source: "folder-cloud"
                                implicitWidth: Tokens.iconSize
                                implicitHeight: implicitWidth
                                Layout.rightMargin: Tokens.spacingSmall
                            }
                            QQC2.Label {
                                text: conn.name
                                font.weight: Font.Medium
                                color: connRow.highlighted ? Tokens.toneText(Kirigami.Theme, "accent") : Kirigami.Theme.textColor
                                elide: Text.ElideRight
                                Layout.fillWidth: true
                            }
                            QQC2.Label {
                                text: conn.summary
                                color: Tokens.secondaryText(Kirigami.Theme)
                                font: Tokens.captionFont
                                elide: Text.ElideMiddle
                                Layout.maximumWidth: Kirigami.Units.gridUnit * 7
                            }
                            QQC2.ToolButton {
                                icon.name: "overflow-menu"
                                display: QQC2.AbstractButton.IconOnly
                                text: i18nc("@action:button", "Connection Actions")
                                implicitWidth: Tokens.px(24)
                                implicitHeight: Tokens.px(24)
                                // Out of the way until the row is pointed at; still takes its place.
                                opacity: connRow.hovered || hovered || connMenu.opened || visualFocus ? 1 : 0
                                QQC2.ToolTip.text: text
                                QQC2.ToolTip.visible: hovered
                                QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                                onClicked: connMenu.popup()
                            }
                        }
                        TapHandler {
                            acceptedButtons: Qt.RightButton
                            onTapped: connMenu.popup()
                        }
                    }

                    QQC2.Menu {
                        id: connMenu
                        objectName: "connMenu-" + conn.name
                        QQC2.MenuItem {
                            objectName: "newBucket"
                            text: i18nc("@action:inmenu", "New Bucket…")
                            icon.name: "list-add"
                            visible: conn.bucketsAvailable
                            height: visible ? implicitHeight : 0
                            onTriggered: {
                                conn.expanded = true
                                newBucketDialog.connectionId = conn.connId
                                newBucketDialog.bucketModel = buckets
                                newBucketDialog.open()
                            }
                        }
                        QQC2.MenuItem {
                            objectName: "refreshBuckets"
                            text: i18nc("@action:inmenu", "Refresh")
                            icon.name: "view-refresh"
                            visible: conn.bucketsAvailable
                            height: visible ? implicitHeight : 0
                            onTriggered: { conn.expanded = true; buckets.reload() }
                        }
                        QQC2.MenuItem {
                            text: i18nc("@action:inmenu", "Edit Connection…")
                            icon.name: "document-edit"
                            onTriggered: applicationWindow().editConnection(conn.connId)
                        }
                        QQC2.MenuSeparator {}
                        QQC2.MenuItem {
                            text: i18nc("@action:inmenu", "Remove Connection…")
                            icon.name: "edit-delete"
                            onTriggered: {
                                removeConnection.connectionId = conn.connId
                                removeConnection.connectionName = conn.name
                                removeConnection.open()
                            }
                        }
                    }

                    QQC2.BusyIndicator {
                        Layout.alignment: Qt.AlignHCenter
                        visible: buckets.loading && conn.expanded && conn.bucketsAvailable
                        running: visible
                        implicitHeight: Kirigami.Units.gridUnit * 2
                    }

                    Repeater {
                        model: conn.expanded && conn.bucketsAvailable ? buckets : null
                        delegate: QQC2.ItemDelegate {
                            id: bucketItem
                            required property int index
                            required property string name
                            required property var versioning
                            required property var objectLock
                            required property var emptySince
                            required property var emptyExpected
                            // Settings bucket.info could not read: unknown, not off.
                            required property var unreadable
                            // Versioning as bucket.info read it; unknown until it
                            // answered, or when it could not read it.
                            readonly property bool versioningKnown: typeof versioning === "string"
                                                                   && !(unreadable || []).includes("versioning")
                            readonly property bool current: conn.connId === sidebar.currentConnectionId && name === sidebar.currentBucket

                            objectName: "bucket-" + name
                            Layout.fillWidth: true
                            implicitHeight: Tokens.controlHeight
                            leftPadding: Tokens.px(28)
                            rightPadding: Tokens.spacing
                            topPadding: 0
                            bottomPadding: 0
                            highlighted: current
                            background: RowBackground { row: bucketItem; current: bucketItem.current }
                            Component.onCompleted: buckets.loadInfo(index)
                            onClicked: sidebar.bucketActivated(conn.connId, conn.name, conn.summary, name, versioning || "")

                            contentItem: RowLayout {
                                spacing: Tokens.spacing
                                Kirigami.Icon {
                                    source: "folder-cloud"
                                    implicitWidth: Tokens.px(15)
                                    implicitHeight: implicitWidth
                                }
                                QQC2.Label {
                                    text: bucketItem.name
                                    font.weight: bucketItem.current ? Font.DemiBold : Font.Normal
                                    color: bucketItem.current ? Tokens.toneText(Kirigami.Theme, "accent") : Kirigami.Theme.textColor
                                    elide: Text.ElideRight
                                    Layout.fillWidth: true
                                }
                                Kirigami.Icon {
                                    visible: bucketItem.versioning === "Enabled"
                                    source: "view-history"
                                    color: bucketItem.current ? Tokens.toneText(Kirigami.Theme, "accent") : Kirigami.Theme.textColor
                                    implicitWidth: Tokens.px(14)
                                    implicitHeight: implicitWidth
                                    QQC2.ToolTip.text: i18n("Versioning enabled")
                                    QQC2.ToolTip.visible: versionHover.hovered
                                    HoverHandler { id: versionHover }
                                }
                                Kirigami.Icon {
                                    objectName: "emptying-" + bucketItem.name
                                    visible: !!bucketItem.emptySince
                                    source: "edit-delete"
                                    color: Kirigami.Theme.negativeTextColor
                                    implicitWidth: Tokens.px(14)
                                    implicitHeight: implicitWidth
                                    QQC2.ToolTip.text: i18n("Being emptied by lifecycle rules since %1; expected to be empty around %2",
                                                            Format.day(bucketItem.emptySince), Format.day(bucketItem.emptyExpected))
                                    QQC2.ToolTip.visible: emptyHover.hovered
                                    HoverHandler { id: emptyHover }
                                }
                                Kirigami.Icon {
                                    visible: bucketItem.objectLock === true
                                    source: "object-locked"
                                    implicitWidth: Tokens.px(14)
                                    implicitHeight: implicitWidth
                                    QQC2.ToolTip.text: i18n("Object Lock enabled")
                                    QQC2.ToolTip.visible: lockHover.hovered
                                    HoverHandler { id: lockHover }
                                }
                            }

                            TapHandler {
                                acceptedButtons: Qt.RightButton
                                onTapped: bucketMenu.popup()
                            }
                            DropArea {
                                readonly property string mimeType: "application/x-octobucket-objects"
                                anchors.fill: parent
                                enabled: sidebar.objectsDropEnabled
                                keys: [mimeType]
                                onDropped: drop => {
                                    sidebar.handleObjectsDrop(drop.getDataAsString(mimeType), conn.connId, bucketItem.name, drop.proposedAction)
                                    drop.accept(drop.proposedAction)
                                }
                                Rectangle {
                                    anchors.fill: parent
                                    visible: parent.containsDrag
                                    radius: Tokens.radiusSmall
                                    color: Qt.alpha(Kirigami.Theme.highlightColor, 0.2)
                                    border.color: Kirigami.Theme.highlightColor
                                }
                            }
                            QQC2.Menu {
                                id: bucketMenu
                                objectName: "bucketMenu-" + bucketItem.name
                                QQC2.MenuItem {
                                    text: i18nc("@action:inmenu", "Bucket Settings…")
                                    icon.name: "configure"
                                    onTriggered: applicationWindow().showBucketSettings(conn.connId, bucketItem.name)
                                }
                                QQC2.MenuItem {
                                    objectName: "enableVersioning"
                                    text: i18nc("@action:inmenu", "Enable Versioning")
                                    icon.name: "view-history"
                                    visible: conn.versioningAvailable && bucketItem.versioningKnown
                                             && bucketItem.versioning !== "Enabled"
                                    height: visible ? implicitHeight : 0
                                    onTriggered: versioningDialog.ask(conn.connId, bucketItem.name, buckets, bucketItem.index, "Enabled")
                                }
                                QQC2.MenuItem {
                                    objectName: "versioningUnreadable"
                                    text: i18nc("@action:inmenu", "Versioning: Could Not Be Read")
                                    icon.name: "dialog-information"
                                    enabled: false
                                    visible: conn.versioningAvailable && (bucketItem.unreadable || []).includes("versioning")
                                    height: visible ? implicitHeight : 0
                                }
                                QQC2.MenuItem {
                                    objectName: "suspendVersioning"
                                    text: i18nc("@action:inmenu", "Suspend Versioning…")
                                    icon.name: "media-playback-pause"
                                    visible: conn.versioningAvailable && conn.canSuspend && bucketItem.versioning === "Enabled"
                                    height: visible ? implicitHeight : 0
                                    onTriggered: versioningDialog.ask(conn.connId, bucketItem.name, buckets, bucketItem.index, "Suspended")
                                }
                                QQC2.MenuSeparator {}
                                QQC2.MenuItem {
                                    text: i18nc("@action:inmenu", "Delete Bucket…")
                                    icon.name: "edit-delete"
                                    onTriggered: {
                                        deleteBucket.bucketModel = buckets
                                        deleteBucket.ask(conn.connId, bucketItem.name, bucketItem.objectLock === true)
                                    }
                                }
                            }
                        }
                    }

                    QQC2.Label {
                        objectName: visible ? "browseUnavailable" : ""
                        visible: conn.expanded && conn.nothingToBrowse
                        readonly property string reasonText: BackendTexts.reason(Profiles.feature(conn.profile, "buckets") ? Profiles.feature(conn.profile, "buckets").reason : "")
                        text: reasonText ? i18n("Nothing to browse: %1.", reasonText) : i18n("Nothing to browse in this connection.")
                        font: Tokens.smallFont
                        color: Tokens.secondaryText(Kirigami.Theme)
                        wrapMode: Text.Wrap
                        Layout.fillWidth: true
                        Layout.leftMargin: Tokens.px(28)
                        Layout.rightMargin: Tokens.spacing
                        Layout.bottomMargin: Tokens.spacingSmall
                    }

                    QQC2.Label {
                        visible: conn.expanded && conn.bucketsAvailable && !buckets.loading && buckets.count === 0 && buckets.errorString === ""
                        text: i18n("No buckets")
                        font: Tokens.smallFont
                        color: Tokens.secondaryText(Kirigami.Theme)
                        Layout.leftMargin: Tokens.px(28)
                        Layout.bottomMargin: Tokens.spacingSmall
                    }
                }
            }
        }
    }

    AppDialog {
        id: versioningDialog
        property string connectionId
        property string bucketName
        property var bucketModel
        property int row: -1
        property string status

        function ask(connId, name, model, r, st) {
            connectionId = connId
            bucketName = name
            bucketModel = model
            row = r
            status = st
            open()
        }

        title: status === "Enabled" ? i18nc("@title:dialog", "Enable Versioning") : i18nc("@title:dialog", "Suspend Versioning")
        preferredWidth: Kirigami.Units.gridUnit * 26
        destructive: status !== "Enabled"
        primaryAction: Kirigami.Action {
            text: versioningDialog.status === "Enabled" ? i18nc("@action:button", "Enable") : i18nc("@action:button", "Suspend")
            onTriggered: {
                const d = versioningDialog
                Api.bucketSetVersioning({ connectionId: d.connectionId, bucket: d.bucketName, status: d.status }, (r, error) => {
                    d.close()
                    if (error) {
                        sidebar.errorOccurred(error.message)
                        return
                    }
                    d.bucketModel.refreshInfo(d.row)
                    // What the bucket's profile offers may depend on it (moves).
                    Profiles.invalidate(d.connectionId)
                    sidebar.versioningChanged(d.connectionId, d.bucketName, d.status)
                })
            }
        }

        ColumnLayout {
            QQC2.Label {
                text: versioningDialog.status === "Enabled"
                      ? i18n("Keep every version of every object in “%1”? Deleted objects can then be restored. Storage grows with each change; versioning can later be suspended but never fully turned off.", versioningDialog.bucketName)
                      : i18n("Stop creating new versions in “%1”? Existing versions stay. New writes overwrite the “null” version, and deletes can no longer be undone for them.", versioningDialog.bucketName)
                wrapMode: Text.Wrap
                lineHeight: 1.15
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }
    }

    NewBucketDialog {
        id: newBucketDialog
        objectName: "newBucketDialog"
        property var bucketModel
        onCreated: if (bucketModel) bucketModel.reload()
        onListStale: if (bucketModel) bucketModel.reload()
    }

    DangerConfirm {
        id: removeConnection
        objectName: "removeConnectionDialog"
        property string connectionId
        property string connectionName
        // connection.keyedObjects: what the encryption keys keep of it.
        property var keyed: ({ objects: 0, keys: [] })
        readonly property string keyNames: keyed.keys.map(k => k.name).join(", ")
        onAboutToShow: {
            keyed = { objects: 0, keys: [] }
            const id = connectionId
            Api.connectionKeyedObjects({ id: id }, (r, error) => {
                if (!error && id === removeConnection.connectionId)
                    removeConnection.keyed = r
            })
        }
        title: i18nc("@title:dialog", "Remove Connection")
        message: {
            const base = i18n("Remove the connection “%1”? Its credentials are deleted from the keyring. Buckets and data are not touched.", connectionName)
            if (keyed.keys.length === 0)
                return base
            const kept = keyed.objects > 0
                ? i18np("%1 known object in it is encrypted with a saved key (%2).", "%1 known objects in it are encrypted with saved keys (%2).", keyed.objects, keyNames)
                : i18n("Objects in it were encrypted with saved keys (%1).", keyNames)
            return base + "\n\n" + kept + " " + i18n("The keys stay in the vault, which keeps counting these objects after the removal. Do not delete such a key while the objects are needed: without it they cannot be read, also through a connection added again.")
        }
        actionText: i18nc("@action:button", "Remove Connection")
        onConfirmed: Api.connectionDelete({ id: connectionId }, (result, error) => {
            if (error) {
                sidebar.errorOccurred(BackendTexts.errorText(error))
                // Removed all the same: only its keyring entries were left.
                if (error.detail !== "connectionSecretsLeft")
                    return
            }
            Profiles.invalidate(connectionId)
            if (ObjectClipboard.connectionId === connectionId)
                ObjectClipboard.clear()
            sidebar.connectionRemoved(connectionId)
            ConnectionList.reload()
        })
    }

    BucketDeleteDialog {
        id: deleteBucket
        objectName: "bucketDeleteDialog"
        property var bucketModel
        onDeleted: {
            if (bucketName === sidebar.currentBucket)
                sidebar.connectionRemoved(connectionId) // closes the table view
            bucketModel.reload()
        }
        onEmptyingChanged: {
            bucketModel.refreshInfo(bucketModel.indexOf("name", bucketName))
            sidebar.emptyingChanged(connectionId, bucketName)
        }
        onSettingsRequested: applicationWindow().showBucketSettings(connectionId, bucketName)
    }
}
