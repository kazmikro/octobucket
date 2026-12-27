// SPDX-License-Identifier: Apache-2.0
// Quitting while operations run: asks first (what is running comes from
// app.activity), and when the user quits anyway lets the backend cancel them
// and clean up before the application exits. quitReady() says it may exit now.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app

AppDialog {
    id: guard

    // The answer of app.activity the dialog shows.
    property var activity: null
    // The user chose to quit: the backend is stopping.
    property bool stopping: false

    signal quitReady()

    // Quits at once when nothing runs (or there is no backend to ask), else
    // asks.
    function request() {
        if (stopping)
            return
        if (!Backend.ready) {
            quitReady()
            return
        }
        Api.appActivity({}, (r, err) => {
            if (err || !r.active) {
                guard.quitReady()
                return
            }
            guard.activity = r
            guard.open()
        })
    }

    function quitAnyway() {
        stopping = true
        Backend.shutdown()
    }

    function activityLines() {
        const a = activity
        if (!a)
            return []
        const lines = []
        if (a.uploads > 0)
            lines.push(i18np("%1 upload", "%1 uploads", a.uploads))
        if (a.downloads > 0)
            lines.push(i18np("%1 download", "%1 downloads", a.downloads))
        if (a.copies > 0)
            lines.push(i18np("%1 copy in the browser", "%1 copies in the browser", a.copies))
        if (a.moves > 0)
            lines.push(i18np("%1 move in the browser", "%1 moves in the browser", a.moves))
        if (a.deletions > 0)
            lines.push(i18np("%1 deletion", "%1 deletions", a.deletions))
        if (a.restores > 0)
            lines.push(i18np("%1 restore", "%1 restores", a.restores))
        if (a.scans > 0)
            lines.push(i18np("%1 encryption check", "%1 encryption checks", a.scans))
        for (const j of (a.jobs || [])) {
            // A locked backend hides the names.
            if (!j.name)
                lines.push(j.queued ? i18n("a synchronization job (waiting to start)")
                                    : i18n("a synchronization job"))
            else
                lines.push(j.queued ? i18nc("%1 job name", "the job “%1” (waiting to start)", j.name)
                                    : i18nc("%1 job name", "the job “%1”", j.name))
        }
        return lines
    }

    function findCancel(item) {
        for (const child of item.children) {
            if (child.objectName === "dialogCancel")
                return child
            const found = findCancel(child)
            if (found)
                return found
        }
        return null
    }

    objectName: "quitConfirm"
    title: stopping ? i18nc("@title:dialog", "Stopping…") : i18nc("@title:dialog", "Operations Are Running")
    preferredWidth: Kirigami.Units.gridUnit * 28
    closePolicy: stopping ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape
    showCloseButton: !stopping
    destructive: true
    cancelText: i18nc("@action:button", "Keep Running")
    cancelEnabled: !stopping
    primaryAction: Kirigami.Action {
        objectName: "quitAnyway"
        text: i18nc("@action:button", "Quit Anyway")
        icon.name: "application-exit"
        enabled: !guard.stopping
        onTriggered: guard.quitAnyway()
    }
    // "Keep Running" is the default: Enter or Space on the open dialog keeps the
    // operations.
    onOpened: {
        const cancel = findCancel(footer)
        if (cancel)
            cancel.forceActiveFocus()
    }

    Connections {
        target: Backend
        function onStateChanged() {
            if (guard.stopping && (Backend.stateName === "stopped" || Backend.stateName === "failed"))
                guard.quitReady()
        }
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.Label {
            visible: !guard.stopping
            text: i18n("Octobucket is still working on:")
            wrapMode: Text.Wrap
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
        QQC2.Label {
            objectName: "quitActivity"
            visible: !guard.stopping
            text: guard.activityLines().map(l => "• " + l).join("\n")
            wrapMode: Text.Wrap
            font.weight: Font.DemiBold
            Layout.fillWidth: true
            Layout.preferredWidth: 1
        }
        MessageBanner {
            objectName: "quitConsequences"
            visible: !guard.stopping
            Layout.fillWidth: true
            tone: "warning"
            text: i18n("Quitting cancels all of it. Uploads and downloads that did not finish start again from the beginning next time; a move in progress leaves the items it already copied in both places; a deletion or a restore stops part-way, and what it already deleted or restored stays that way; a job stops where it is. Nothing resumes by itself.")
        }
        RowLayout {
            visible: guard.stopping
            spacing: Tokens.spacing
            Layout.fillWidth: true
            QQC2.BusyIndicator {
                running: guard.stopping
                implicitHeight: Kirigami.Units.gridUnit * 1.5
            }
            QQC2.Label {
                objectName: "quitStopping"
                text: i18n("Cancelling the operations and cleaning up what they left on the storage. Octobucket closes when this is done.")
                wrapMode: Text.Wrap
                Layout.fillWidth: true
                Layout.preferredWidth: 1
            }
        }
    }
}
