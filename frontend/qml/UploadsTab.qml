// SPDX-License-Identifier: Apache-2.0
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

ColumnLayout {
    id: tab

    property string connectionId
    property string bucket
    property string partialNote
    // Params of the profile's multipartUploads: the suggested and the
    // largest age for aborting old uploads.
    property var params: ({})

    property var uploads: []
    property var checked: ({})
    property bool loading: false
    property string error: ""
    readonly property int checkedCount: Object.keys(checked).filter(k => checked[k]).length
    // bucket.planAbortUploads for the abort being confirmed, and its filter.
    property var plan: null
    property var planParams: null
    // The uploads changed between the plan and the abort: the dialog shows the new plan.
    property bool replanned: false

    spacing: 0
    Component.onCompleted: load()

    function load() {
        loading = true
        Api.bucketListUploads({ connectionId: connectionId, bucket: bucket }, (r, err) => {
            loading = false
            error = err ? err.message : ""
            uploads = err ? [] : r.items
            checked = {}
        })
    }

    // Asks the backend what the abort would take now and has the user confirm
    // exactly that.
    function requestAbort(params, changed) {
        loading = true
        Api.bucketPlanAbortUploads(Object.assign({ connectionId: connectionId, bucket: bucket }, params), (r, err) => {
            loading = false
            if (err) {
                error = BackendTexts.errorText(err)
                return
            }
            error = ""
            plan = r
            planParams = params
            if (r.count === 0) {
                applicationWindow().showPassiveNotification(i18n("No unfinished upload matches: nothing to abort."))
                load()
                return
            }
            replanned = !!changed
            abortConfirm.open()
        })
    }

    function planText() {
        const p = plan
        if (!p)
            return ""
        const lines = [i18np("Abort %1 unfinished upload?", "Abort %1 unfinished uploads?", p.count)]
        if (p.oldest && p.newest)
            lines.push(p.oldest === p.newest
                       ? i18n("Started %1.", Format.dateTime(new Date(p.oldest)))
                       : i18n("Started between %1 and %2.", Format.dateTime(new Date(p.oldest)), Format.dateTime(new Date(p.newest))))
        if (p.parts > 0)
            lines.push(p.uncounted > 0
                       ? i18np("At least %1 part (%2) uploaded so far is deleted.", "At least %1 parts (%2) uploaded so far are deleted.", p.parts, Format.size(p.size))
                       : i18np("%1 part (%2) uploaded so far is deleted.", "%1 parts (%2) uploaded so far are deleted.", p.parts, Format.size(p.size)))
        lines.push(i18n("An upload still in progress in another program (for example a backup tool) fails and has to start again from the beginning. This cannot be undone."))
        return lines.join("\n\n")
    }

    function abort() {
        loading = true
        const params = Object.assign({ connectionId: connectionId, bucket: bucket, plan: plan.plan }, planParams)
        Api.bucketAbortUploads(params, (r, err) => {
            loading = false
            if (err && err.detail === "abortPlanChanged") {
                tab.requestAbort(planParams, true)
                return
            }
            if (err)
                error = BackendTexts.errorText(err)
            else if (r.errors.length > 0)
                error = i18np("%1 upload could not be aborted", "%1 uploads could not be aborted", r.errors.length)
            else if (r.alreadyGone > 0)
                applicationWindow().showPassiveNotification(
                    i18np("%1 upload aborted", "%1 uploads aborted", r.aborted) + "; "
                    + i18np("%1 was already gone (finished or aborted elsewhere)", "%1 were already gone (finished or aborted elsewhere)", r.alreadyGone))
            else
                applicationWindow().showPassiveNotification(i18np("%1 upload aborted", "%1 uploads aborted", r.aborted))
            load()
        })
    }

    function setAllChecked(on) {
        const c = {}
        if (on)
            uploads.forEach(u => c[u.uploadId] = true)
        checked = c
    }

    QQC2.ScrollView {
        id: scroll
        Layout.fillWidth: true
        Layout.fillHeight: true
        contentWidth: availableWidth

        ColumnLayout {
            width: scroll.availableWidth
            spacing: 0

            ColumnLayout {
                Layout.fillWidth: true
                Layout.maximumWidth: Tokens.px(920)
                Layout.alignment: Qt.AlignHCenter
                Layout.leftMargin: Tokens.pageMargin
                Layout.rightMargin: Tokens.pageMargin
                Layout.topMargin: Tokens.px(20)
                Layout.bottomMargin: Tokens.pageMargin
                spacing: Tokens.px(14)

                RowLayout {
                    Layout.fillWidth: true
                    spacing: Tokens.spacingLarge
                    QQC2.Label {
                        Layout.fillWidth: true
                        wrapMode: Text.Wrap
                        lineHeight: 1.1
                        color: Tokens.secondaryText(Kirigami.Theme)
                        text: i18n("Interrupted multipart uploads keep their parts stored (and billed) until they are aborted.")
                    }
                    QQC2.Button {
                        text: i18nc("@action:button", "Refresh")
                        icon.name: "view-refresh"
                        implicitHeight: Tokens.controlHeightMedium
                        onClicked: tab.load()
                    }
                }
                MessageBanner {
                    Layout.fillWidth: true
                    visible: tab.partialNote !== ""
                    tone: "info"
                    text: tab.partialNote
                }
                MessageBanner {
                    Layout.fillWidth: true
                    visible: tab.error !== ""
                    tone: "negative"
                    text: tab.error
                }

                // Empty state
                Card {
                    Layout.fillWidth: true
                    visible: list.count === 0 && !tab.loading
                    RowLayout {
                        Layout.fillWidth: true
                        spacing: Tokens.px(10)
                        Kirigami.Icon {
                            source: "dialog-ok"
                            color: Tokens.toneColor(Kirigami.Theme, "positive")
                            implicitWidth: Kirigami.Units.iconSizes.smallMedium
                            implicitHeight: implicitWidth
                        }
                        QQC2.Label {
                            Layout.fillWidth: true
                            wrapMode: Text.Wrap
                            text: i18n("No unfinished uploads")
                        }
                    }
                }

                QQC2.Control {
                    id: table
                    Layout.fillWidth: true
                    visible: list.count > 0
                    leftPadding: 1
                    rightPadding: 1
                    topPadding: 1
                    bottomPadding: 1
                    Kirigami.Theme.colorSet: Kirigami.Theme.View
                    Kirigami.Theme.inherit: false
                    background: Rectangle {
                        radius: Tokens.radius
                        color: table.Kirigami.Theme.backgroundColor
                        border.width: 1
                        border.color: Tokens.frameColor(table.Kirigami.Theme)
                    }
                    contentItem: ColumnLayout {
                        spacing: 0
                        RowLayout {
                            Layout.fillWidth: true
                            Layout.leftMargin: Tokens.spacingXLarge
                            Layout.rightMargin: Tokens.spacingXLarge
                            Layout.preferredHeight: Tokens.px(34)
                            spacing: Tokens.spacing
                            QQC2.CheckBox {
                                objectName: "selectAllUploads"
                                Layout.preferredWidth: Tokens.px(28)
                                checked: list.count > 0 && tab.checkedCount === list.count
                                tristate: false
                                onToggled: tab.setAllChecked(checked)
                                QQC2.ToolTip.text: i18nc("@info:tooltip", "Select all")
                                QQC2.ToolTip.visible: hovered
                                QQC2.ToolTip.delay: Kirigami.Units.toolTipDelay
                            }
                            ColumnTitle { text: i18nc("@title:column", "Object"); Layout.fillWidth: true }
                            ColumnTitle { text: i18nc("@title:column", "Started"); Layout.preferredWidth: Tokens.px(150) }
                            ColumnTitle {
                                text: i18nc("@title:column", "Uploaded")
                                Layout.preferredWidth: Tokens.px(150)
                                horizontalAlignment: Text.AlignRight
                            }
                        }
                        ListView {
                            id: list
                            objectName: "uploadList"
                            Layout.fillWidth: true
                            Layout.preferredHeight: contentHeight
                            interactive: false
                            model: tab.uploads
                            delegate: Rectangle {
                                id: row
                                required property var modelData
                                readonly property bool on: !!tab.checked[modelData.uploadId]
                                width: ListView.view.width
                                height: Tokens.rowHeightLarge
                                color: on ? Tokens.toneBackground(Kirigami.Theme, "accent") : "transparent"
                                Kirigami.Separator { anchors.top: parent.top; width: parent.width }
                                RowLayout {
                                    anchors.fill: parent
                                    anchors.leftMargin: Tokens.spacingXLarge
                                    anchors.rightMargin: Tokens.spacingXLarge
                                    spacing: Tokens.spacing
                                    QQC2.CheckBox {
                                        Layout.preferredWidth: Tokens.px(28)
                                        checked: row.on
                                        onToggled: {
                                            const c = Object.assign({}, tab.checked)
                                            c[row.modelData.uploadId] = checked
                                            tab.checked = c
                                        }
                                    }
                                    QQC2.Label {
                                        text: row.modelData.key
                                        font: Tokens.monoFont
                                        elide: Text.ElideMiddle
                                        Layout.fillWidth: true
                                    }
                                    QQC2.Label {
                                        text: Format.dateTime(new Date(row.modelData.initiated))
                                        color: Tokens.secondaryText(Kirigami.Theme)
                                        elide: Text.ElideRight
                                        Layout.preferredWidth: Tokens.px(150)
                                    }
                                    QQC2.Label {
                                        text: row.modelData.parts < 0 ? "—" : i18np("%1 part", "%1 parts", row.modelData.parts) + " · " + Format.size(row.modelData.size)
                                        Layout.preferredWidth: Tokens.px(150)
                                        horizontalAlignment: Text.AlignRight
                                        elide: Text.ElideLeft
                                    }
                                }
                            }
                        }
                    }
                }

                GridLayout {
                    Layout.fillWidth: true
                    columns: width > Tokens.px(680) ? 2 : 1
                    columnSpacing: Tokens.spacingLarge
                    rowSpacing: Tokens.spacingLarge

                    Card {
                        Layout.fillWidth: true
                        Layout.preferredWidth: 1
                        Layout.alignment: Qt.AlignTop
                        title: i18nc("@title:group", "Selected")
                        contentSpacing: Tokens.px(10)
                        QQC2.Label {
                            Layout.fillWidth: true
                            wrapMode: Text.Wrap
                            text: i18np("%1 upload selected.", "%1 uploads selected.", tab.checkedCount)
                        }
                        AccentButton {
                            objectName: "abortSelected"
                            kind: "destructive"
                            text: i18nc("@action:button", "Abort Selected")
                            icon.name: "dialog-cancel"
                            implicitHeight: Tokens.controlHeightLarge
                            enabled: !tab.loading && tab.checkedCount > 0
                            onClicked: tab.requestAbort({ uploads: tab.uploads.filter(u => tab.checked[u.uploadId]).map(u => ({ key: u.key, uploadId: u.uploadId })) })
                        }
                    }
                    Card {
                        Layout.fillWidth: true
                        Layout.preferredWidth: 1
                        Layout.alignment: Qt.AlignTop
                        title: i18nc("@title:group", "All old ones")
                        contentSpacing: Tokens.px(10)
                        RowLayout {
                            Layout.fillWidth: true
                            spacing: Tokens.spacing
                            QQC2.Label { text: i18nc("@label:spinbox", "Older than, days:") }
                            QQC2.SpinBox {
                                id: days
                                implicitHeight: Tokens.controlHeightMedium
                                from: 1; to: tab.params.maxOlderThanDays || 1; value: tab.params.olderThanDays || 1
                            }
                        }
                        AccentButton {
                            objectName: "abortOlder"
                            kind: "destructiveOutline"
                            text: i18nc("@action:button", "Abort Older…")
                            implicitHeight: Tokens.controlHeightLarge
                            enabled: !tab.loading && list.count > 0
                            onClicked: tab.requestAbort({ olderThanDays: days.value })
                        }
                    }
                }
            }
        }
    }

    DangerConfirm {
        id: abortConfirm
        objectName: "abortConfirm"
        title: i18nc("@title:dialog", "Abort Unfinished Uploads")
        message: (tab.replanned ? i18n("The unfinished uploads changed since you asked: this is what would be aborted now.") + "\n\n" : "")
                 + tab.planText()
        actionText: tab.plan ? i18np("Abort %1 Upload", "Abort %1 Uploads", tab.plan.count) : ""
        onConfirmed: tab.abort()
    }
}
