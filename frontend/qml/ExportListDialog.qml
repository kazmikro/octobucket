// SPDX-License-Identifier: Apache-2.0
// Writes the list of the objects of a folder (recursively) to a CSV file the
// user picked; progress comes from operation.progress notifications.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts
import "Format.js" as Format

AppDialog {
    id: dialog

    property string path: ""
    property bool busy: false
    property int done: 0
    property string opId: ""
    property var callId: 0
    property var outcome: null
    property string error: ""

    function start(connectionId, bucket, prefix, file) {
        path = file
        done = 0
        outcome = null
        error = ""
        busy = true
        opId = "export-" + Date.now()
        open()
        callId = Api.objectExportList({ connectionId: connectionId, bucket: bucket, prefix: prefix,
                                        path: file, opId: opId }, (r, err) => {
            busy = false
            if (err)
                error = err.kind === "canceled" ? i18n("Stopped. No file was written.")
                                                : BackendTexts.errorText(err)
            else
                outcome = r
        })
    }

    // Stops a running export; the request then ends with kind "canceled".
    function stop() {
        if (busy)
            Backend.cancel(callId)
    }

    title: i18nc("@title:dialog", "Export File List")
    preferredWidth: Kirigami.Units.gridUnit * 28
    closePolicy: busy ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside
    showCancel: !busy
    cancelText: i18nc("@action:button", "Close")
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
            if (method === "operation.progress" && params.opId === dialog.opId)
                dialog.done = params.done
        }
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.Label {
            objectName: "exportStatus"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.Wrap
            lineHeight: 1.15
            // Visible from the start: Kirigami.Dialog sizes its body by what is
            // visible when it is made, and does not grow an empty one later.
            visible: dialog.error === ""
            text: dialog.outcome
                  ? i18np("%1 object (%2) written to %3", "%1 objects (%2) written to %3",
                          dialog.outcome.objects, Format.size(dialog.outcome.bytes), dialog.path)
                  : i18np("Listing… %1 object so far", "Listing… %1 objects so far", dialog.done)
        }

        ThinProgress {
            thickness: 8
            Layout.fillWidth: true
            visible: dialog.busy
            indeterminate: true
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.error !== ""
            tone: "negative"
            text: dialog.error
        }
    }
}
