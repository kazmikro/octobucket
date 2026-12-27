// SPDX-License-Identifier: Apache-2.0
// Checks the encryption of every object under a prefix, or of a random
// sample of them. This is the only place where the number of requests grows
// with the size of the prefix, so it says how many before it starts.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app

AppDialog {
    id: dialog

    property string connectionId
    property string bucket
    property string prefix
    property var keyNames: ({})

    // A check ran: listings may show more than before.
    signal checked()

    // "setup" | "running" | "done"
    property string phase: "setup"
    property int objectCount: -1 // -1 = counting
    property int knownCount: 0
    property var scan: null
    property string scanId: ""
    property string error: ""
    property bool ran: false
    property bool sampling: false
    // Objects remembered with one mode, listed on request.
    property string listedMode: ""
    property var listed: []
    property string listedNext: ""

    readonly property var modes: ["sseC", "sseCKeyMismatch", "sseCNoKey", "sseS3", "sseKms", "notDetected", "unknown"]
    readonly property int toAsk: Math.max(0, objectCount - knownCount)

    title: i18nc("@title:dialog", "Check Encryption")
    preferredWidth: Kirigami.Units.gridUnit * 32
    closePolicy: phase === "running" ? QQC2.Popup.NoAutoClose : QQC2.Popup.CloseOnEscape | QQC2.Popup.CloseOnPressOutside
    showCancel: phase !== "running"
    cancelText: i18nc("@action:button", "Close")
    primaryAction: Kirigami.Action {
        text: dialog.phase === "done" ? i18nc("@action:button", "Check Again") : i18nc("@action:button", "Check")
        visible: dialog.phase !== "running"
        enabled: dialog.objectCount > 0
        onTriggered: dialog.phase === "done" ? dialog.start(dialog.connectionId, dialog.bucket, dialog.prefix) : dialog.run()
    }
    secondaryActions: [
        Kirigami.Action {
            text: i18nc("@action:button", "Stop")
            visible: dialog.phase === "running"
            onTriggered: dialog.stop()
        }
    ]

    function start(conn, bucketName, underPrefix) {
        connectionId = conn
        bucket = bucketName
        prefix = underPrefix
        phase = "setup"
        objectCount = -1
        knownCount = 0
        scan = null
        scanId = ""
        error = ""
        ran = false
        sampling = false
        listedMode = ""
        listed = []
        open()
        const where = { connectionId: connectionId, bucket: bucket, prefix: prefix }
        Api.objectCount(where, (r, err) => {
            if (err)
                error = err.message
            else
                objectCount = r.objects
        })
        Api.encryptionSummary(where, (r, err) => {
            if (!err)
                knownCount = r.known
        })
    }

    function run() {
        error = ""
        listedMode = ""
        listed = []
        const kind = sampling ? "sample" : "full"
        Api.encryptionScanStart({ connectionId: connectionId, bucket: bucket, prefix: prefix,
                                                kind: kind, sampleSize: sampleSize.value }, (r, err) => {
            if (err) {
                error = err.message
                return
            }
            scanId = r.id
            scan = r
            phase = "running"
            ran = true
        })
    }

    function stop() {
        Api.encryptionScanCancel({ id: scanId }, (r, err) => {
            if (err)
                error = err.message
        })
    }

    function list(mode, more) {
        if (!more) {
            listed = []
            listedNext = ""
        }
        listedMode = mode
        Api.encryptionFind({ connectionId: connectionId, bucket: bucket, prefix: prefix,
                                          mode: mode, after: listedNext }, (r, err) => {
            if (err) {
                error = err.message
                return
            }
            listed = listed.concat(r.items)
            listedNext = r.next
        })
    }

    onClosed: if (ran) checked()

    Connections {
        target: Backend
        function onNotificationReceived(method, params) {
            if (method !== "encryption.scan" || params.id !== dialog.scanId)
                return
            dialog.scan = params
            if (params.state !== "running") {
                dialog.phase = "done"
                if (params.state === "failed")
                    dialog.error = params.message
            }
        }
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        QQC2.Label {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.Wrap
            text: dialog.prefix !== "" ? i18n("Folder “%1” of the bucket “%2”.", dialog.prefix, dialog.bucket)
                                       : i18n("The whole bucket “%1”.", dialog.bucket)
        }

        // Before the check: what it will cost
        ColumnLayout {
            visible: dialog.phase === "setup"
            spacing: Tokens.spacingMedium
            Layout.fillWidth: true

            HintLabel {
                objectName: "scanEstimate"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                text: dialog.objectCount < 0
                      ? i18n("Counting the objects…")
                      : i18np("%1 object", "%1 objects", dialog.objectCount) + ". "
                        + i18np("%1 is already known.", "%1 are already known.", dialog.knownCount) + " "
                        + i18np("A full check takes about %1 HEAD request (two for an object under an SSE-C key).",
                                "A full check takes about %1 HEAD requests (two for an object under an SSE-C key).", dialog.toAsk)
            }
            OptionCard {
                id: fullChoice
                objectName: "scanFull"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                checked: !dialog.sampling
                title: i18nc("@option:radio", "Check every object")
                onClicked: dialog.sampling = false
            }
            OptionCard {
                id: sampleChoice
                objectName: "scanSample"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                checked: dialog.sampling
                title: i18nc("@option:radio", "Check a random sample of")
                description: i18n("A sample answers “does it look consistent?” quickly; it proves nothing about the objects it did not pick.")
                onClicked: dialog.sampling = true

                RowLayout {
                    spacing: Tokens.spacing
                    QQC2.SpinBox {
                        id: sampleSize
                        objectName: "scanSampleSize"
                        implicitHeight: Tokens.controlHeightMedium
                        from: 10
                        to: 100000
                        stepSize: 100
                        value: 500
                        enabled: dialog.sampling
                    }
                    QQC2.Label { text: i18nc("@label after a spin box: … objects", "objects") }
                }
            }
            HintLabel {
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                text: i18n("A check that was stopped continues where it stopped: what it found is remembered.")
            }
        }

        // While it runs, and the outcome
        ColumnLayout {
            visible: dialog.phase !== "setup" && !!dialog.scan
            spacing: Tokens.spacingLarge
            Layout.fillWidth: true

            ThinProgress {
                thickness: 8
                Layout.fillWidth: true
                visible: dialog.phase === "running"
                from: 0
                to: Math.max(1, dialog.scan ? dialog.scan.selected : 1)
                value: dialog.scan ? dialog.scan.checked + dialog.scan.failed : 0
                indeterminate: !!dialog.scan && dialog.scan.kind === "sample" && dialog.scan.checked === 0
            }
            HintLabel {
                objectName: "scanProgress"
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                text: {
                    const s = dialog.scan
                    if (!s)
                        return ""
                    const head = s.state === "running" ? i18n("Checking…")
                               : s.state === "canceled" ? i18n("Stopped.")
                               : s.state === "failed" ? i18n("Failed.") : i18n("Done.")
                    const cover = s.kind === "sample"
                        ? i18nc("%1 checked, %2 sample size, %3 objects", "Checked %1 of a sample of %2 (of %3 objects).",
                                s.checked, s.selected, s.listed)
                        : i18nc("%1 checked, %2 listed objects", "Checked %1 of %2 objects.", s.checked, s.listed)
                    return head + " " + cover + " "
                           + i18np("%1 HEAD request", "%1 HEAD requests", s.requests) + ", "
                           + i18np("%1 answer was already known.", "%1 answers were already known.", s.cached)
                           + (s.failed > 0 ? " " + i18np("%1 object could not be checked.", "%1 objects could not be checked.", s.failed) : "")
                }
            }

            ColumnLayout {
                spacing: Tokens.spacing
                Layout.fillWidth: true
                Repeater {
                    model: dialog.modes.filter(m => dialog.scan && dialog.scan.counts[m] > 0)
                    delegate: RowLayout {
                        id: countRow
                        required property string modelData
                        readonly property int n: dialog.scan ? (dialog.scan.counts[modelData] || 0) : 0
                        spacing: Tokens.spacingLarge
                        QQC2.Label {
                            text: Number(countRow.n).toLocaleString(Qt.locale(), "f", 0)
                            horizontalAlignment: Text.AlignRight
                            font.features: { "tnum": 1 }
                            font.weight: Font.DemiBold
                            Layout.preferredWidth: Tokens.px(44)
                        }
                        EncryptionChip {
                            mode: countRow.modelData
                            Layout.preferredWidth: Kirigami.Units.gridUnit * 12
                        }
                        Kirigami.LinkButton {
                            objectName: "scanList-" + countRow.modelData
                            visible: dialog.phase === "done"
                            text: i18nc("@action:button", "Show objects")
                            font: Tokens.smallFont
                            onClicked: dialog.list(countRow.modelData, false)
                        }
                    }
                }
            }
            HintLabel {
                Layout.fillWidth: true
                Layout.preferredWidth: 1
                visible: dialog.phase === "done"
                text: i18n("“Not detected” means the server reports no encryption; it does not show encryption done before upload or silently by the provider.")
            }
        }

        // Objects of one status
        ColumnLayout {
            visible: dialog.listedMode !== ""
            spacing: Tokens.spacing
            Layout.fillWidth: true

            QQC2.ScrollView {
                Layout.fillWidth: true
                Layout.preferredHeight: Kirigami.Units.gridUnit * 10
                Kirigami.Theme.colorSet: Kirigami.Theme.View
                Kirigami.Theme.inherit: false
                background: Rectangle {
                    color: Tokens.subtleBackground(Kirigami.Theme)
                    radius: Tokens.radiusSmall
                    border.width: 1
                    border.color: Tokens.separatorColor(Kirigami.Theme)
                }
                ListView {
                    objectName: "scanFound"
                    model: dialog.listed
                    clip: true
                    topMargin: Tokens.spacing
                    bottomMargin: Tokens.spacing
                    delegate: QQC2.Label {
                        required property var modelData
                        width: ListView.view.width
                        leftPadding: Tokens.bannerPaddingH
                        rightPadding: Tokens.bannerPaddingH
                        readonly property string keyName: dialog.keyNames[modelData.encryption.keyId] || ""
                        text: modelData.key
                              + (keyName === "" ? ""
                                 : modelData.encryption.mode === "sseCKeyMismatch"
                                   ? "  ·  " + i18nc("%1 key name", "tried %1", keyName)
                                   : "  ·  " + keyName)
                        font: Tokens.monoFont
                        elide: Text.ElideMiddle
                    }
                }
            }
            Kirigami.LinkButton {
                visible: dialog.listedNext !== ""
                text: i18nc("@action:button", "Show more")
                onClicked: dialog.list(dialog.listedMode, true)
            }
        }

        MessageBanner {
            objectName: "scanError"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.error !== ""
            tone: "negative"
            text: dialog.error
        }
    }
}
