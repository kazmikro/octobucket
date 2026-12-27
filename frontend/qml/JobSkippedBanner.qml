// SPDX-License-Identifier: Apache-2.0
// What a job leaves out of its source without an error (skipped of a run or
// of a dry run): shown, or a finished run would look complete.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import "BackendTexts.js" as BackendTexts

MessageBanner {
    id: banner

    // {paths: [{path, reason}], counts: {reason: n}, truncated?}
    property var report: null
    // A dry run: nothing was left out yet.
    property bool planned: false

    readonly property var counts: report && report.counts ? report.counts : ({})
    readonly property var paths: report && report.paths ? report.paths : []
    readonly property string summary: Object.keys(counts).filter(code => counts[code] > 0)
                                            .map(code => BackendTexts.jobSkipped(code, counts[code]) || code).join(", ")

    visible: summary !== ""
    tone: "warning"
    text: planned ? i18n("Will not be copied: %1.", summary) : i18n("Not copied: %1.", summary)

    QQC2.Label {
        objectName: "jobSkippedPaths"
        Layout.fillWidth: true
        wrapMode: Text.WrapAnywhere
        textFormat: Text.PlainText
        font: Tokens.monoFont
        color: banner.foreground
        text: banner.paths.slice(0, 20).map(p => i18nc("%1 path, %2 why it is not copied", "%1 — %2", p.path,
                                                        BackendTexts.jobSkipReason(p.reason))).join("\n")
              + (banner.paths.length > 20 || (banner.report && banner.report.truncated) ? "\n…" : "")
    }
}
