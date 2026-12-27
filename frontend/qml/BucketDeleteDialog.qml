// SPDX-License-Identifier: Apache-2.0
// Delete a bucket. An empty bucket is deleted directly; a non-empty one is
// either emptied now through the API (all versions, markers and unfinished
// uploads) or left to the provider: lifecycle rules delete everything within
// a few days without request costs, and the empty bucket is deleted later.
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
    property string bucketName
    property bool objectLock: false
    readonly property var profile: Profiles.get(connectionId, bucketName)
    // The provider can empty the bucket by lifecycle rules (bucket.scheduleEmpty).
    readonly property bool canEmptyByRules: Profiles.available(profile, "lifecycle")
                                            && Profiles.params(profile, "lifecycle").emptyByRules !== false

    // loading | empty | full | scheduled (rules just added)
    property string phase: "loading"
    property var emptyState: ({ scheduled: false, since: "", empty: false })
    property string choice: "now" // now | lifecycle
    property bool busy: false
    property bool stoppable: false // a running "delete everything now"
    property var callId: 0
    property int removed: -1
    property string error: ""
    property var warnings: []
    property string expected: "" // bucket.scheduleEmpty: when it should be empty

    // bucket.scheduleEmpty could not confirm what the provider stored
    readonly property bool unconfirmed: warnings.indexOf("unconfirmed") >= 0
    readonly property bool needsConfirm: phase === "empty" || phase === "full"
    // "Delete everything now" under way: only the progress and Stop are shown.
    readonly property bool emptyingNow: stoppable && phase === "full"
    readonly property bool canConfirm: !busy && needsConfirm && typed.text === bucketName
                                       && !(phase === "full" && choice === "lifecycle"
                                            && (emptyState.scheduled || !canEmptyByRules))

    signal deleted()
    signal emptyingChanged() // emptying scheduled or stopped: bucket info is stale
    signal settingsRequested() // open Bucket Settings (Lifecycle) for this bucket

    // Counts the openings: every reply is for the opening it was asked in
    // (the connection and bucket shown then), and dropped after another.
    property int openSeq: 0
    property string opId: ""

    function ask(connId, name, lock) {
        ++openSeq
        connectionId = connId
        bucketName = name
        objectLock = !!lock
        phase = "loading"
        choice = "now"
        busy = false
        stoppable = false
        removed = -1
        error = ""
        warnings = []
        typed.text = ""
        open()
        loadState()
    }

    function loadState() {
        const seq = openSeq
        Api.bucketEmptyState({ connectionId: connectionId, bucket: bucketName }, (r, err) => {
            if (seq !== dialog.openSeq)
                return
            if (err) {
                // cannot tell (e.g. no permission to list versions): offer everything
                emptyState = { scheduled: false, since: "", empty: false }
                phase = "full"
                return
            }
            emptyState = r
            phase = r.empty ? "empty" : "full"
            if (needsConfirm)
                typed.forceActiveFocus()
        })
    }

    function sinceText() {
        return Format.day(emptyState.since)
    }

    function confirm() {
        const seq = openSeq
        busy = true
        error = ""
        removed = -1
        if (phase === "full" && choice === "lifecycle") {
            Api.bucketScheduleEmpty({ connectionId: connectionId, bucket: bucketName }, (r, err) => {
                if (seq !== dialog.openSeq)
                    return
                busy = false
                if (err) {
                    error = BackendTexts.errorText(err)
                    return
                }
                warnings = r.warnings
                expected = r.expected || ""
                phase = "scheduled"
                dialog.emptyingChanged()
            })
            return
        }
        stoppable = true
        opId = "empty-" + seq + "-" + bucketName
        callId = Api.bucketDelete({ connectionId: connectionId, name: bucketName, force: phase === "full", opId: opId },
                                  (r, err) => dialog.deleteDone(seq, err))
    }

    // How bucket.delete ended for the opening seq.
    function deleteDone(seq, err) {
        if (seq !== openSeq)
            return
        busy = false
        stoppable = false
        if (!err || err.kind === "notFound") {
            // notFound: the backend confirmed the bucket is gone (deleted
            // elsewhere, or by an earlier attempt whose answer was lost).
            dialog.deleted()
            dialog.close()
            return
        }
        const removedText = removed > 0
                            ? " " + i18np("%1 item was removed before that and does not come back.",
                                          "%1 items were removed before that and do not come back.", removed)
                            : ""
        if (err.kind === "canceled") {
            error = i18n("Stopped. The bucket is still there; what was removed before that is gone.") + removedText
            return
        }
        error = BackendTexts.errorText(err) + removedText
        if (err.detail === "bucketNotEmpty")
            loadState() // written to meanwhile: offer emptying what is there now
    }

    // Stops "Delete everything now"; the request then ends with kind "canceled".
    function stop() {
        if (stoppable)
            Backend.cancel(callId)
    }

    function stopEmptying() {
        const seq = openSeq
        busy = true
        Api.bucketCancelEmpty({ connectionId: connectionId, bucket: bucketName }, (r, err) => {
            if (seq !== dialog.openSeq)
                return
            busy = false
            if (err) {
                error = BackendTexts.errorText(err)
                return
            }
            emptyState = Object.assign({}, emptyState, { scheduled: false, since: "" })
            dialog.emptyingChanged()
        })
    }

    Connections {
        target: Backend
        function onNotificationReceived(method, params) {
            if (method === "operation.progress" && params.opId === dialog.opId)
                dialog.removed = params.done
        }
    }

    title: phase === "full" ? i18nc("@title:dialog", "Empty and Delete Bucket")
         : phase === "scheduled" && unconfirmed ? i18nc("@title:dialog", "Emptying Not Confirmed")
         : phase === "scheduled" ? i18nc("@title:dialog", "Emptying Scheduled")
         : i18nc("@title:dialog", "Delete Bucket")
    preferredWidth: Kirigami.Units.gridUnit * 30
    closePolicy: busy ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside
    destructive: phase === "empty" || (phase === "full" && choice === "now")
    cancelText: phase === "scheduled" ? i18nc("@action:button", "Close") : i18nc("@action:button", "Cancel")
    cancelEnabled: !busy
    showCancel: !stoppable
    footerNote: stoppable ? i18n("Stopping keeps the bucket; what was already deleted is not restored.") : ""
    primaryAction: confirmAction
    secondaryActions: [stopAction]

    component Choice: OptionCard {
        property string choiceId
        objectName: "choice-" + choiceId
        Layout.fillWidth: true
        Layout.preferredWidth: 1
        checked: dialog.choice === choiceId
        onClicked: dialog.choice = choiceId
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.BusyIndicator {
            visible: dialog.phase === "loading"
            running: visible
            Layout.alignment: Qt.AlignHCenter
        }

        QQC2.Label {
            objectName: "deleteMessage"
            visible: (dialog.phase === "empty" || dialog.phase === "full") && !dialog.emptyingNow
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.Wrap
            lineHeight: 1.15
            text: dialog.phase === "empty"
                  ? i18n("Delete the empty bucket “%1”?", dialog.bucketName)
                  : i18n("The bucket “%1” is not empty. Everything in it — objects, old versions, delete markers and unfinished uploads — has to be deleted first. This cannot be undone.", dialog.bucketName)
        }

        // emptying by lifecycle is already running
        MessageBanner {
            objectName: "emptyingRunning"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.phase === "full" && dialog.emptyState.scheduled && !dialog.emptyingNow
            tone: "info"
            text: i18n("The provider has been emptying this bucket since %1. A rule deletes an object a day after it was written, and lifecycle rules run about once a day: expect the bucket to be empty around %2. It still contains data.",
                       dialog.sinceText(), Format.day(dialog.emptyState.expected || ""))
                  + " " + i18n("Stopping keeps what is still there; what the provider has deleted already does not come back.")
            QQC2.Button {
                text: i18nc("@action:button", "Stop Emptying")
                implicitHeight: Tokens.controlHeightSmall
                enabled: !dialog.busy
                onClicked: dialog.stopEmptying()
            }
        }

        ColumnLayout {
            visible: dialog.phase === "full" && !dialog.emptyingNow
            Layout.fillWidth: true
            spacing: Tokens.spacingMedium

            SectionLabel { text: i18nc("@title:group", "How to empty") }
            Choice {
                choiceId: "now"
                title: i18nc("@option:radio", "Delete everything now")
                description: i18n("Deletes all objects, versions and unfinished uploads right away, then the bucket. With many objects this takes a while and many requests.")
            }
            Choice {
                choiceId: "lifecycle"
                visible: dialog.canEmptyByRules
                enabled: !dialog.emptyState.scheduled
                title: i18nc("@option:radio", "Let the provider empty it")
                description: (dialog.emptyState.scheduled ? i18n("Already running.") + " " : "")
                             + i18n("Adds lifecycle rules: the provider deletes everything within a few days (rules run about once a day), without request costs. Then delete the empty bucket.")
                             + (dialog.objectLock ? " " + i18n("Versions under Object Lock are only deleted after their retention ends.") : "")
            }
        }

        // done: rules added
        MessageBanner {
            objectName: "emptyingScheduled"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            // not confirmed: only the warning says what is known
            visible: dialog.phase === "scheduled" && !dialog.unconfirmed
            tone: dialog.warnings.indexOf("current") >= 0 ? "negative" : "positive"
            text: i18n("Emptying scheduled. A rule deletes an object a day after it was written, and the provider applies rules about once a day: “%1” should be empty around %2. Afterwards, “Delete Bucket…” removes the empty bucket. It can be stopped in Bucket Settings → Lifecycle.",
                       dialog.bucketName, Format.day(dialog.expected))
                  + " " + i18n("While it runs, uploads, copies and new folders into the bucket are refused: the provider would delete them too.")
                  + " " + i18n("Stopping keeps what is still there; what the provider has deleted already does not come back.")
        }
        Repeater {
            model: dialog.phase === "scheduled" ? dialog.warnings : []
            delegate: MessageBanner {
                required property string modelData
                objectName: "emptyWarning-" + modelData
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                tone: modelData === "current" ? "negative" : "warning"
                text: BackendTexts.emptyWarning(modelData)
            }
        }

        ColumnLayout {
            visible: dialog.needsConfirm && !dialog.emptyingNow
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            QQC2.Label {
                text: i18n("Type <b>%1</b> to confirm:", dialog.bucketName)
                textFormat: Text.StyledText
                font.weight: Font.Medium
                wrapMode: Text.Wrap
                Layout.fillWidth: true
            }
            QQC2.TextField {
                id: typed
                objectName: "confirmField"
                enabled: !dialog.busy
                Layout.fillWidth: true
                implicitHeight: Tokens.controlHeightLarge
                font: Tokens.monoFont
                onAccepted: if (dialog.canConfirm) dialog.confirm()
            }
        }

        ColumnLayout {
            visible: dialog.emptyingNow
            spacing: Tokens.spacing
            Layout.fillWidth: true

            QQC2.Label {
                text: i18n("Deleting the contents of “%1”…", dialog.bucketName)
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
            ThinProgress {
                thickness: 8
                indeterminate: true
                Layout.fillWidth: true
            }
            HintLabel {
                visible: dialog.removed >= 0
                text: i18np("%1 item removed", "%1 items removed", dialog.removed)
            }
        }

        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.error !== ""
            tone: "negative"
            text: dialog.error
        }
    }

    Kirigami.Action {
        id: stopAction
        text: i18nc("@action:button", "Stop")
        visible: dialog.stoppable
        onTriggered: dialog.stop()
    }
    Kirigami.Action {
        id: confirmAction
        text: dialog.phase === "scheduled" ? i18nc("@action:button", "Bucket Settings…")
              : dialog.phase === "full" && dialog.choice === "lifecycle" ? i18nc("@action:button", "Schedule Emptying")
              : dialog.phase === "full" ? i18nc("@action:button", "Empty and Delete")
              : i18nc("@action:button", "Delete Bucket")
        visible: !dialog.stoppable
        enabled: dialog.phase === "scheduled" || dialog.canConfirm
        onTriggered: {
            if (dialog.phase === "scheduled") {
                dialog.close()
                dialog.settingsRequested()
            } else {
                dialog.confirm()
            }
        }
    }
}
