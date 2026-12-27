// SPDX-License-Identifier: Apache-2.0
// Editor of a short structured text (a bucket policy): syntax highlighting,
// line numbers, indentation as you type, a marked line and search (Ctrl+F).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.kde.syntaxhighlighting

ColumnLayout {
    id: root

    property alias text: area.text
    property alias readOnly: area.readOnly
    property alias placeholderText: area.placeholderText
    // A KSyntaxHighlighting definition name ("JSON"); "" for plain text.
    property string syntax: ""
    // 1-based line to mark as wrong, 0 for none.
    property int errorLine: 0
    // Frames the editor in the negative tone.
    property bool invalid: false
    property int indentWidth: 2
    readonly property alias editorActiveFocus: area.activeFocus
    readonly property bool searching: searchBar.visible

    spacing: Tokens.spacingSmall

    // Replaces the whole text. Qt warns when that happens under a selection.
    function setText(t) {
        area.deselect()
        area.text = t
    }

    function openSearch() {
        searchBar.visible = true
        if (area.selectedText !== "" && area.selectedText.indexOf("\n") < 0)
            searchField.text = area.selectedText
        searchField.forceActiveFocus()
        searchField.selectAll()
    }
    function closeSearch() {
        searchBar.visible = false
        findMatches()
        area.forceActiveFocus()
    }

    // Search: case-insensitive. Typing in the search field goes to the first
    // match from the cursor; editing the text only recounts.
    property var matches: []
    property int currentMatch: -1
    function findMatches() {
        const needle = searchField.text.toLowerCase()
        const found = []
        if (searchBar.visible && needle !== "") {
            const hay = area.text.toLowerCase()
            for (let i = hay.indexOf(needle); i >= 0 && found.length < 1000; i = hay.indexOf(needle, i + needle.length))
                found.push(i)
        }
        matches = found
        if (currentMatch >= found.length)
            currentMatch = found.length - 1
    }
    function searchFromCursor() {
        findMatches()
        if (matches.length === 0) {
            currentMatch = -1
            return
        }
        const i = matches.findIndex(m => m >= area.selectionStart)
        showMatch(i < 0 ? 0 : i)
    }
    function showMatch(i) {
        currentMatch = i
        const start = matches[i]
        area.select(start, start + searchField.text.length)
        ensureVisible(area.positionToRectangle(start))
    }
    function step(delta) {
        if (matches.length > 0)
            showMatch((currentMatch + delta + matches.length) % matches.length)
    }

    function ensureVisible(r) {
        const f = scroll.contentItem
        const pad = lineHeight
        if (r.y < f.contentY)
            f.contentY = Math.max(0, r.y - pad)
        else if (r.y + r.height > f.contentY + f.height)
            f.contentY = r.y + r.height - f.height + pad
        if (r.x - gutter.width < f.contentX)
            f.contentX = Math.max(0, r.x - gutter.width - pad)
        else if (r.x > f.contentX + f.width - pad)
            f.contentX = r.x - f.width + 2 * pad
    }

    readonly property real lineHeight: area.lineCount > 0 ? area.contentHeight / area.lineCount : metrics.height

    // Editing helpers: indentation follows the line above and the brackets.
    function lineStartOf(pos) {
        return area.text.lastIndexOf("\n", pos - 1) + 1
    }
    function newline() {
        if (area.selectedText !== "")
            area.remove(area.selectionStart, area.selectionEnd)
        const pos = area.cursorPosition
        const t = area.text
        const head = t.slice(lineStartOf(pos), pos)
        const indent = /^[ \t]*/.exec(head)[0]
        const unit = " ".repeat(indentWidth)
        const opens = /[{\[]\s*$/.test(head)
        const closesNext = /^[ \t]*[}\]]/.test(t.slice(pos))
        if (opens && closesNext) {
            area.insert(pos, "\n" + indent + unit + "\n" + indent)
            area.cursorPosition = pos + 1 + indent.length + unit.length
        } else {
            area.insert(pos, "\n" + indent + (opens ? unit : ""))
        }
    }
    // Indents (outdent false) or outdents the lines of the selection; without
    // a selection Tab inserts one indent at the cursor.
    function indentLines(outdent) {
        const unit = " ".repeat(indentWidth)
        if (!outdent && area.selectedText === "") {
            area.insert(area.cursorPosition, unit)
            return
        }
        const start = lineStartOf(area.selectionStart)
        let end = area.text.indexOf("\n", Math.max(area.selectionEnd - 1, area.selectionStart))
        if (end < 0)
            end = area.text.length
        const lines = area.text.slice(start, end).split("\n")
        const changed = lines.map(l => outdent ? l.replace(new RegExp("^ {1," + indentWidth + "}"), "") : unit + l).join("\n")
        if (changed === lines.join("\n"))
            return
        area.deselect()
        area.remove(start, end)
        area.insert(start, changed)
        area.select(start, start + changed.length)
    }
    // A closing bracket typed on an empty line goes one indent left.
    function closeBracket(ch) {
        if (area.selectedText !== "")
            area.remove(area.selectionStart, area.selectionEnd)
        const pos = area.cursorPosition
        const start = lineStartOf(pos)
        const head = area.text.slice(start, pos)
        if (/^ +$/.test(head) && head.length >= indentWidth) {
            area.remove(pos - indentWidth, pos)
            area.insert(pos - indentWidth, ch)
        } else {
            area.insert(pos, ch)
        }
    }

    FontMetrics {
        id: metrics
        font: Tokens.monoFont
    }

    Shortcut {
        sequences: [StandardKey.Find]
        enabled: root.visible && root.enabled
        onActivated: root.openSearch()
    }
    Shortcut {
        sequences: [StandardKey.FindNext]
        enabled: root.visible && root.searching
        onActivated: root.step(1)
    }
    Shortcut {
        sequences: [StandardKey.FindPrevious]
        enabled: root.visible && root.searching
        onActivated: root.step(-1)
    }

    RowLayout {
        id: searchBar
        objectName: "editorSearch"
        visible: false
        Layout.fillWidth: true
        spacing: Tokens.spacingSmall

        Kirigami.SearchField {
            id: searchField
            objectName: "editorSearchField"
            Layout.fillWidth: true
            placeholderText: i18nc("@info:placeholder", "Find in text…")
            delaySearch: false
            autoAccept: false
            Keys.onReturnPressed: event => root.step(event.modifiers & Qt.ShiftModifier ? -1 : 1)
            Keys.onEnterPressed: event => root.step(event.modifiers & Qt.ShiftModifier ? -1 : 1)
            Keys.onEscapePressed: root.closeSearch()
            onTextChanged: root.searchFromCursor()
        }
        HintLabel {
            objectName: "editorSearchCount"
            visible: searchField.text !== ""
            text: root.matches.length === 0 ? i18nc("@info search", "No matches")
                : i18nc("@info search, %1 current match, %2 matches", "%1 of %2", root.currentMatch + 1, root.matches.length)
            color: root.matches.length === 0 ? Kirigami.Theme.negativeTextColor : Tokens.secondaryText(Kirigami.Theme)
        }
        QQC2.ToolButton {
            icon.name: "go-up"
            display: QQC2.AbstractButton.IconOnly
            text: i18nc("@action:button", "Previous Match")
            enabled: root.matches.length > 0
            QQC2.ToolTip.text: text
            QQC2.ToolTip.visible: hovered
            onClicked: root.step(-1)
        }
        QQC2.ToolButton {
            icon.name: "go-down"
            display: QQC2.AbstractButton.IconOnly
            text: i18nc("@action:button", "Next Match")
            enabled: root.matches.length > 0
            QQC2.ToolTip.text: text
            QQC2.ToolTip.visible: hovered
            onClicked: root.step(1)
        }
        QQC2.ToolButton {
            icon.name: "window-close-symbolic"
            display: QQC2.AbstractButton.IconOnly
            text: i18nc("@action:button", "Close Search")
            QQC2.ToolTip.text: text
            QQC2.ToolTip.visible: hovered
            onClicked: root.closeSearch()
        }
    }

    QQC2.ScrollView {
        id: scroll
        Layout.fillWidth: true
        Layout.fillHeight: true
        Kirigami.Theme.colorSet: Kirigami.Theme.View
        Kirigami.Theme.inherit: false
        background: Rectangle {
            radius: Tokens.radius
            color: scroll.Kirigami.Theme.backgroundColor
            border.width: 1
            border.color: root.invalid ? Tokens.toneColor(scroll.Kirigami.Theme, "negative")
                        : area.activeFocus ? scroll.Kirigami.Theme.focusColor
                        : Tokens.frameColor(scroll.Kirigami.Theme)
        }

        QQC2.TextArea {
            id: area
            objectName: "codeEditorArea"
            font: Tokens.monoFont
            leftPadding: gutter.width + Tokens.px(10)
            rightPadding: Tokens.px(14)
            topPadding: Tokens.spacingLarge
            bottomPadding: Tokens.spacingLarge
            wrapMode: TextEdit.NoWrap
            persistentSelection: true
            background: null
            onTextChanged: if (root.searching) root.findMatches()

            Keys.onPressed: event => {
                if (area.readOnly)
                    return
                const plain = !(event.modifiers & (Qt.ControlModifier | Qt.AltModifier | Qt.MetaModifier))
                if (event.key === Qt.Key_Tab && (event.modifiers & Qt.ControlModifier)) {
                    area.nextItemInFocusChain(true).forceActiveFocus(Qt.TabFocusReason)
                } else if (event.key === Qt.Key_Backtab && (event.modifiers & Qt.ControlModifier)) {
                    area.nextItemInFocusChain(false).forceActiveFocus(Qt.BacktabFocusReason)
                } else if (event.key === Qt.Key_Tab && plain) {
                    root.indentLines(false)
                } else if (event.key === Qt.Key_Backtab) {
                    root.indentLines(true)
                } else if ((event.key === Qt.Key_Return || event.key === Qt.Key_Enter) && plain
                           && !(event.modifiers & Qt.ShiftModifier)) {
                    root.newline()
                } else if ((event.text === "}" || event.text === "]") && plain) {
                    root.closeBracket(event.text)
                } else if (event.key === Qt.Key_Escape && root.searching) {
                    root.closeSearch()
                } else {
                    return
                }
                event.accepted = true
            }

            SyntaxHighlighter {
                textEdit: root.syntax !== "" ? area : null
                definition: root.syntax
                theme: Repository.defaultTheme(
                    Kirigami.ColorUtils.brightnessForColor(scroll.Kirigami.Theme.backgroundColor) === Kirigami.ColorUtils.Dark
                    ? Repository.DarkTheme : Repository.LightTheme)
            }

            // Behind the text: the current line, the marked line, the matches.
            Rectangle {
                z: -1
                visible: area.activeFocus && root.errorLine === 0
                x: 0
                width: Math.max(area.width, area.contentWidth + area.leftPadding + area.rightPadding)
                y: area.cursorRectangle.y
                height: area.cursorRectangle.height
                color: Kirigami.ColorUtils.tintWithAlpha(scroll.Kirigami.Theme.backgroundColor, scroll.Kirigami.Theme.highlightColor, 0.06)
            }
            Rectangle {
                objectName: "editorErrorLine"
                z: -1
                visible: root.errorLine > 0 && root.errorLine <= area.lineCount
                x: 0
                width: Math.max(area.width, area.contentWidth + area.leftPadding + area.rightPadding)
                y: area.topPadding + (root.errorLine - 1) * root.lineHeight
                height: root.lineHeight
                color: Tokens.toneBackground(scroll.Kirigami.Theme, "negative")
            }
            Repeater {
                model: root.matches
                delegate: Rectangle {
                    required property int modelData
                    // Recomputed when the text changes (the matches do then).
                    readonly property rect from: area.positionToRectangle(modelData)
                    readonly property rect to: area.positionToRectangle(modelData + searchField.text.length)
                    z: -1
                    x: from.x
                    y: from.y
                    width: Math.max(1, to.x - from.x)
                    height: from.height
                    radius: 2
                    color: Kirigami.ColorUtils.tintWithAlpha(scroll.Kirigami.Theme.backgroundColor, Kirigami.Theme.neutralTextColor, 0.35)
                }
            }

            // Line numbers, pinned to the left while the text scrolls sideways.
            Rectangle {
                id: gutter
                z: 1
                x: scroll.contentItem.contentX
                y: 0
                width: metrics.advanceWidth("0".repeat(Math.max(3, String(area.lineCount).length))) + 2 * Tokens.spacing
                height: Math.max(area.height, scroll.height)
                color: Kirigami.ColorUtils.tintWithAlpha(scroll.Kirigami.Theme.backgroundColor, scroll.Kirigami.Theme.textColor, 0.03)
                radius: Tokens.radius

                Kirigami.Separator {
                    anchors { right: parent.right; top: parent.top; bottom: parent.bottom }
                }
                Repeater {
                    model: area.lineCount
                    delegate: QQC2.Label {
                        required property int index
                        x: 0
                        width: gutter.width - Tokens.spacing
                        y: area.topPadding + index * root.lineHeight
                        height: root.lineHeight
                        verticalAlignment: Text.AlignVCenter
                        horizontalAlignment: Text.AlignRight
                        text: index + 1
                        font: Tokens.monoSmallFont
                        color: index + 1 === root.errorLine ? Kirigami.Theme.negativeTextColor : Tokens.secondaryText(Kirigami.Theme)
                    }
                }
            }
        }
    }
}
