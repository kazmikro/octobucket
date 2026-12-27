// SPDX-License-Identifier: Apache-2.0
// Deletes selected objects and folders (recursively). Folders are counted
// first so the user sees how much will go; progress comes from
// operation.progress notifications.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

AppDialog {
    id: dialog

    property string connectionId
    property string bucket
    property bool versioned: false
    signal finished()

    property var keys: []
    property var prefixes: []
    property int counted: -1 // objects inside selected folders, -1 = counting
    property real countedBytes: 0
    property bool busy: false
    property int done: 0
    property int total: 0
    property string opId: ""
    property var callId: 0
    property var outcome: null
    property string error: ""
    // Why object.delete would not delete a selected folder (object.count's
    // deleteReason), "" if it would.
    property string refusal: ""

    property int countSeq: 0

    function start(k, p) {
        const seq = ++countSeq
        keys = k
        prefixes = p
        counted = p.length > 0 ? -1 : 0
        countedBytes = 0
        busy = false
        done = 0
        total = 0
        outcome = null
        error = ""
        refusal = ""
        open()
        let pending = p.length
        let objs = 0, bytes = 0
        for (const prefix of p) {
            Api.objectCount({ connectionId: connectionId, bucket: bucket, prefix: prefix }, (r, err) => {
                if (seq !== dialog.countSeq)
                    return
                if (err) {
                    error = BackendTexts.errorText(err)
                } else {
                    objs += r.objects
                    bytes += r.bytes
                    if (r.deleteReason)
                        refusal = r.deleteReason
                }
                if (--pending === 0) {
                    counted = objs
                    countedBytes = bytes
                }
            })
        }
    }

    function run() {
        busy = true
        opId = "delete-" + Date.now()
        callId = Api.objectDelete({ connectionId: connectionId, bucket: bucket, keys: keys, prefixes: prefixes, opId: opId }, (r, err) => {
            dialog.showResult(r, err)
            dialog.finished()
        })
    }

    // How object.delete ended: its reply, or its error with what was done
    // before it (partial).
    function showResult(r, err) {
        busy = false
        if (err) {
            outcome = err.partial || null
            error = err.kind === "canceled" ? i18n("Stopped. What was deleted before that stays deleted.")
                                            : BackendTexts.errorText(err)
            return
        }
        outcome = r
        if (r.failed === 0)
            close()
    }

    // Stops a running deletion; the request then ends with kind "canceled".
    function stop() {
        if (busy)
            Backend.cancel(callId)
    }

    title: i18nc("@title:dialog", "Delete")
    preferredWidth: Kirigami.Units.gridUnit * 28
    closePolicy: busy ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside
    destructive: true
    showCancel: !busy
    cancelText: outcome ? i18nc("@action:button", "Close") : i18nc("@action:button", "Cancel")
    primaryAction: Kirigami.Action {
        text: i18nc("@action:button", "Delete")
        visible: !dialog.outcome
        enabled: !dialog.busy && dialog.counted >= 0 && dialog.error === "" && dialog.refusal === ""
        onTriggered: dialog.run()
    }
    secondaryActions: [
        Kirigami.Action {
            text: i18nc("@action:button", "Stop")
            visible: dialog.busy
            onTriggered: dialog.stop()
        }
    ]

    Connections {
        target: Backend
        function onNotificationReceived(method, params) {
            if (method === "operation.progress" && params.opId === dialog.opId) {
                dialog.done = params.done
                dialog.total = params.total
            }
        }
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.Label {
            objectName: "deleteSummary"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.Wrap
            lineHeight: 1.15
            visible: !dialog.outcome && dialog.refusal === ""
            text: {
                const parts = []
                if (dialog.keys.length > 0)
                    parts.push(i18np("%1 object", "%1 objects", dialog.keys.length))
                if (dialog.prefixes.length > 0) {
                    parts.push(dialog.counted < 0
                               ? i18np("%1 folder (counting…)", "%1 folders (counting…)", dialog.prefixes.length)
                               : i18np("%1 folder with %2", "%1 folders with %2", dialog.prefixes.length,
                                       i18np("%1 object", "%1 objects", dialog.counted) + ", " + Format.size(dialog.countedBytes)))
                }
                return i18n("Delete %1?", parts.join(i18nc("list separator", " and ")))
            }
        }

        MessageBanner {
            objectName: "deleteRefusal"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: !dialog.outcome && dialog.refusal !== ""
            tone: "warning"
            text: BackendTexts.detail(dialog.refusal)
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: !dialog.outcome && dialog.refusal === ""
            tone: dialog.versioned ? "info" : "warning"
            text: dialog.versioned
                  ? i18n("Versioning is enabled: deleted objects get a delete marker and can be restored later.")
                  : i18n("Versioning is not enabled for this bucket: deleted objects cannot be restored.")
        }

        ThinProgress {
            thickness: 8
            Layout.fillWidth: true
            visible: dialog.busy
            from: 0
            to: Math.max(1, dialog.total)
            value: dialog.done
            indeterminate: dialog.total <= 0
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.error !== ""
            tone: "negative"
            text: dialog.error
        }

        ColumnLayout {
            visible: !!dialog.outcome
            spacing: Tokens.spacingLarge
            Layout.fillWidth: true

            QQC2.Label {
                objectName: "deleteOutcome"
                text: {
                    const o = dialog.outcome
                    if (!o)
                        return ""
                    let t = dialog.error !== ""
                            ? i18np("Before that, %1 object was deleted.", "Before that, %1 objects were deleted.", o.deleted)
                            : i18np("%1 object deleted.", "%1 objects deleted.", o.deleted)
                    if (o.failed > 0)
                        t += " " + i18np("%1 could not be deleted:", "%1 could not be deleted:", o.failed)
                    return t
                }
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
            MessageBanner {
                visible: !!dialog.outcome && dialog.outcome.errors.length > 0
                tone: "negative"
                showIcon: false
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                Repeater {
                    model: dialog.outcome ? dialog.outcome.errors.slice(0, 10) : []
                    delegate: QQC2.Label {
                        required property var modelData
                        text: modelData.key + " — " + (BackendTexts.detail(modelData.detail)
                              || modelData.code + (modelData.message ? ": " + modelData.message : ""))
                        font: Tokens.monoFont
                        wrapMode: Text.WrapAnywhere
                        color: Tokens.toneText(Kirigami.Theme, "negative")
                        Layout.fillWidth: true
                        Layout.preferredWidth: 1
                    }
                }
                QQC2.Label {
                    objectName: "deleteMoreFailures"
                    readonly property int more: dialog.outcome
                                                ? dialog.outcome.failed - Math.min(10, dialog.outcome.errors.length) : 0
                    visible: more > 0
                    text: i18np("…and %1 more.", "…and %1 more.", more)
                    wrapMode: Text.Wrap
                    color: Tokens.toneText(Kirigami.Theme, "negative")
                    Layout.fillWidth: true
                    Layout.preferredWidth: 1
                }
            }
        }
    }
}
