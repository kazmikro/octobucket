// SPDX-License-Identifier: Apache-2.0
// Settings of a connection, inside ConnectionPage: one input per field of the
// descriptor's schema (descriptor.form, descriptor.sections; docs/rpc.md).
// Values of secret fields go to the draft's secrets, the others to its
// settings ("a.b": b of the object a); a secret taken from a file
// (fromFile) goes to the draft's files as the file's path; a signIn field
// signs in (signin.*) and the draft refers to the finished sign-in
// (signInId). What is derived, required or wrong is
// the backend's word (provider.resolve, through the page, which sets
// `resolved`, `derivedFields` and `fieldErrors`); this form knows no kind.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Dialogs
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "../BackendTexts.js" as BackendTexts

ColumnLayout {
    id: form
    objectName: "schemaSettings"

    property var descriptor: null
    property bool editing: false
    property int columns: 2
    // provider.resolve: the normalized settings, the derived fields whose
    // value is the derived one, and the problems.
    property var resolved: ({})
    property var derivedFields: []
    property var fieldErrors: []
    // Names of the secrets stored for the edited connection.
    property var storedSecrets: []
    // Field id → value as edited (strings, booleans for bool fields, numbers
    // for number fields; undefined for an empty number: the backend's default).
    property var values: ({})
    // Derived fields the user entered a value of their own in (id → true);
    // the others send "" and show the backend's value.
    property var manual: ({})
    // Fields the user changed (id → true): their problems show even empty.
    property var touched: ({})
    // Stored secrets to remove (id → true), for fields the kind clears with "".
    property var clears: ({})
    // Secrets taken from files (id → local path), for fields with fromFile:
    // the backend reads the file; a field has a typed value or a file.
    property var files: ({})
    // Sections opened by the user or for a saved connection (id → true).
    property var openSections: ({})
    // The edited connection ("" for a new one): a sign-in to it says whether
    // the account is another one.
    property string connectionId: ""
    // The finished sign-in the draft refers to; the one waiting for the
    // browser or a code ({id, url, modes, call}), its error and whether it
    // signed in as another account than the saved one.
    property string signInId: ""
    property var signInFlow: null
    property string signInError: ""
    property bool accountChanged: false
    // After fill: the next answer of provider.resolve says which derived
    // fields hold the derived value.
    property bool adopting: false
    // The fields and kind the values were last set up for (reset keeps the
    // values of fields a provider of the same kind has as well).
    property var lastFields: []
    property string lastKind: ""

    readonly property var fields: descriptor && descriptor.form ? descriptor.form : []
    readonly property var sections: descriptor && descriptor.sections ? descriptor.sections : []
    // The fields before the first section, then each section with its fields.
    readonly property var groups: {
        const out = [{ id: "", title: null, collapsed: false, fields: fields.filter(f => !f.section) }]
        for (const s of sections)
            out.push({ id: s.id, title: s.title, collapsed: !!s.collapsed, fields: fields.filter(f => f.section === s.id) })
        return out.filter(g => g.fields.length > 0)
    }
    readonly property var settings: {
        const s = {}
        for (const f of fields) {
            if (f.secret)
                continue
            const v = f.derived && !manual[f.id] ? "" : values[f.id]
            if (v !== undefined)
                setPath(s, f.id, v)
        }
        return s
    }
    // Names of the secrets typed in: the page tells provider.resolve which
    // are there without sending them.
    readonly property var secretsSet: fields.filter(f => f.secret && !!values[f.id]).map(f => f.id)
    // The user changed what a test checks.
    signal edited()

    spacing: Kirigami.Units.gridUnit * 1.3

    // A sign-in still waiting ends with the form.
    Component.onDestruction: cancelSignIn()

    function getPath(obj, id) {
        let v = obj
        for (const key of id.split(".")) {
            if (v === null || typeof v !== "object")
                return undefined
            v = v[key]
        }
        return v
    }

    function setPath(obj, id, v) {
        const keys = id.split(".")
        let o = obj
        for (const key of keys.slice(0, -1)) {
            if (o[key] === undefined || o[key] === null || typeof o[key] !== "object")
                o[key] = {}
            o = o[key]
        }
        o[keys[keys.length - 1]] = v
    }

    function errorOf(id) {
        for (const e of fieldErrors)
            if (e.field === id)
                return e.reason
        return ""
    }

    function errorParamsOf(id) {
        for (const e of fieldErrors)
            if (e.field === id)
                return e.params
        return undefined
    }

    function withEntry(map, id, v) {
        const next = Object.assign({}, map)
        next[id] = v
        return next
    }

    function setValue(id, v) {
        if (values[id] === v)
            return
        if (v && files[id] !== undefined) {
            const next = Object.assign({}, files)
            delete next[id]
            files = next
        }
        values = withEntry(values, id, v)
        touched = withEntry(touched, id, true)
        edited()
    }

    // The user takes over a derived field, starting from the derived value.
    function takeOver(id) {
        values = withEntry(values, id, getPath(resolved, id) || "")
        manual = withEntry(manual, id, true)
        touched = withEntry(touched, id, true)
        edited()
    }

    // The pin of a pin field: as the backend normalized it (its fingerprint)
    // while it is the one in the form.
    function pinOf(id) {
        const v = values[id]
        if (!v || typeof v !== "object")
            return undefined
        const r = getPath(resolved, id)
        return r && typeof r === "object" && r.value === v.value ? r : v
    }

    function setFile(id, path) {
        const next = Object.assign({}, files)
        if (path)
            next[id] = path
        else
            delete next[id]
        files = next
        if (path && values[id])
            values = withEntry(values, id, "")
        touched = withEntry(touched, id, true)
        edited()
    }

    // Sign in to the service: the backend opens the sign-in, the browser
    // goes to its URL, and the open signin.wait ends with the account.
    function startSignIn() {
        cancelSignIn()
        signInError = ""
        const params = { draft: { name: "", provider: descriptor.id, settings: settings } }
        if (connectionId)
            params.id = connectionId
        Api.signinStart(params, (r, err) => {
            if (err) {
                signInError = BackendTexts.errorText(err)
                return
            }
            const id = r.signInId
            signInFlow = { id: id, url: r.url, modes: r.modes, call: 0 }
            Qt.openUrlExternally(r.url)
            const call = Api.signinWait({ signInId: id }, (res, e) => finishSignIn(id, res, e))
            if (signInFlow && signInFlow.id === id)
                signInFlow = Object.assign({}, signInFlow, { call: call })
        })
    }

    // The code the service showed, or the address the browser could not open.
    function completeSignIn(code) {
        const id = signInFlow.id
        Api.signinComplete({ signInId: id, code: code }, (res, e) => finishSignIn(id, res, e))
    }

    function finishSignIn(id, res, err) {
        if (!signInFlow || signInFlow.id !== id)
            return
        signInFlow = null
        if (err) {
            signInError = BackendTexts.errorText(err)
            return
        }
        signInId = id
        accountChanged = res.accountChanged
        edited()
    }

    function cancelSignIn() {
        const f = signInFlow
        if (!f)
            return
        signInFlow = null
        if (f.call)
            Backend.cancel(f.call)
        Api.signinCancel({ signInId: f.id }, () => {})
    }

    function forgetSignIn() {
        cancelSignIn()
        signInId = ""
        signInError = ""
        accountChanged = false
    }

    function setClear(id, on) {
        clears = withEntry(clears, id, on)
        edited()
    }

    function stored(id) {
        return storedSecrets.indexOf(id) >= 0
    }

    function secretValues() {
        const s = {}
        for (const f of fields) {
            if (!f.secret)
                continue
            if (values[f.id])
                s[f.id] = values[f.id]
            else if (f.clear && editing && stored(f.id) && clears[f.id] && files[f.id] === undefined)
                s[f.id] = ""
        }
        return s
    }

    function remember() {
        lastFields = fields
        lastKind = descriptor ? descriptor.kind : ""
    }

    // reset sets the form up for a newly selected provider: the fields'
    // defaults; values without a default and open sections stay where a
    // provider of the same kind has them too (a derived value typed in only
    // between derived fields).
    function reset() {
        const sameKind = !!descriptor && lastKind === descriptor.kind
        const next = {}
        const nextManual = {}
        for (const f of fields) {
            if (!f.secret && f.default !== undefined) {
                next[f.id] = f.default
                continue
            }
            const old = sameKind ? lastFields.find(o => o.id === f.id) : undefined
            if (!old || !!old.derived !== !!f.derived)
                continue
            if (f.derived) {
                if (manual[f.id]) {
                    next[f.id] = values[f.id]
                    nextManual[f.id] = true
                }
            } else if (values[f.id] !== undefined) {
                next[f.id] = values[f.id]
            }
        }
        values = next
        manual = nextManual
        touched = ({})
        clears = ({})
        files = ({})
        forgetSignIn()
        if (!sameKind)
            openSections = ({})
        adopting = false
        remember()
    }

    // fill shows a saved connection (connection.get). A derived field keeps
    // the saved value until provider.resolve says it is the derived one; a
    // collapsed section opens where it holds something.
    function fill(c) {
        storedSecrets = c.secrets || []
        const next = {}
        const nextManual = {}
        for (const f of fields) {
            if (f.secret)
                continue
            const v = getPath(c.settings || {}, f.id)
            if (v !== undefined)
                next[f.id] = v
            if (f.derived)
                nextManual[f.id] = true
        }
        values = next
        manual = nextManual
        touched = ({})
        clears = ({})
        files = ({})
        forgetSignIn()
        const open = {}
        for (const s of sections)
            if (s.collapsed)
                open[s.id] = fields.some(f => f.section === s.id && holdsSomething(f, next[f.id]))
        openSections = open
        adopting = true
        remember()
    }

    function holdsSomething(f, v) {
        if (f.secret)
            return stored(f.id)
        if (v === undefined || v === "" || v === null)
            return false
        return f.default !== undefined ? v !== f.default : v !== false
    }

    onResolvedChanged: {
        if (!resolved || Object.keys(resolved).length === 0)
            return
        if (adopting) {
            const nextManual = Object.assign({}, manual)
            for (const f of fields)
                if (f.derived && derivedFields.indexOf(f.id) >= 0)
                    nextManual[f.id] = false
            manual = nextManual
            adopting = false
        }
        // A value the backend fills in (a normalized path, a default) shows
        // where the user has not typed one.
        const next = Object.assign({}, values)
        let changed = false
        for (const f of fields) {
            const v = getPath(resolved, f.id)
            if (!f.secret && !f.derived && next[f.id] === undefined && v !== undefined) {
                next[f.id] = v
                changed = true
            }
        }
        if (changed)
            values = next
    }

    component SectionTitle: QQC2.Label {
        font.weight: Font.DemiBold
        color: Tokens.secondaryText(Kirigami.Theme)
    }

    Repeater {
        model: form.groups
        delegate: ColumnLayout {
            id: group
            required property var modelData
            readonly property bool open: !modelData.collapsed || !!form.openSections[modelData.id]
            Layout.fillWidth: true
            // A folded section reads as the end of the one before it.
            Layout.topMargin: modelData.collapsed ? Tokens.px(14) - form.spacing : 0
            spacing: Tokens.px(14)

            SectionTitle {
                visible: !!group.modelData.title && !group.modelData.collapsed
                text: BackendTexts.providerText(group.modelData.title)
            }
            QQC2.ToolButton {
                objectName: "section-" + group.modelData.id
                visible: group.modelData.collapsed
                Layout.leftMargin: -Kirigami.Units.smallSpacing
                implicitHeight: Tokens.controlHeight
                text: BackendTexts.providerText(group.modelData.title)
                checkable: true
                checked: group.open
                onToggled: form.openSections = form.withEntry(form.openSections, group.modelData.id, checked)
                contentItem: RowLayout {
                    spacing: Kirigami.Units.smallSpacing
                    Kirigami.Icon {
                        source: group.open ? "arrow-down" : "arrow-right"
                        color: Kirigami.Theme.linkColor
                        implicitWidth: Kirigami.Units.iconSizes.small
                        implicitHeight: implicitWidth
                    }
                    QQC2.Label { text: parent.parent.text; color: Kirigami.Theme.linkColor; font.weight: Font.Medium }
                }
                background: Item {}
            }

            GridLayout {
                visible: group.open
                Layout.fillWidth: true
                columns: form.columns
                columnSpacing: Tokens.px(14)
                rowSpacing: Tokens.px(14)

                Repeater {
                    model: group.modelData.fields
                    delegate: ColumnLayout {
                        id: field
                        required property var modelData
                        readonly property string fieldId: modelData.id
                        readonly property string type: modelData.type
                        readonly property var value: form.values[fieldId]
                        readonly property bool derived: !!modelData.derived && !form.manual[fieldId]
                        // What a text input shows: the backend's value while derived.
                        readonly property string shown: derived ? String(form.getPath(form.resolved, fieldId) || "")
                                                                : typeof value === "string" ? value : ""
                        readonly property string error: form.errorOf(fieldId)
                        readonly property bool showError: error !== "" && (!!form.touched[fieldId] || shown !== ""
                                                                           || (value !== undefined && typeof value !== "string"))
                        readonly property string placeholder: modelData.placeholderText ? BackendTexts.providerText(modelData.placeholderText)
                                                                                        : (modelData.placeholder || "")
                        Layout.fillWidth: true
                        Layout.columnSpan: modelData.half ? 1 : form.columns
                        Layout.preferredWidth: 1 // equal grid columns
                        Layout.alignment: Qt.AlignTop
                        spacing: Tokens.spacingMedium

                        QQC2.Label {
                            visible: field.type !== "bool"
                            text: BackendTexts.providerText(field.modelData.label)
                            font.weight: Font.Medium
                        }
                        RowLayout {
                            Layout.fillWidth: true
                            visible: ["text", "url", "path"].indexOf(field.type) >= 0
                            QQC2.TextField {
                                id: textInput
                                objectName: ["text", "url", "path"].indexOf(field.type) >= 0 ? "field-" + field.fieldId : ""
                                Layout.fillWidth: true
                                implicitHeight: Tokens.controlHeightLarge
                                font: field.modelData.monospace || field.type === "url" || field.type === "path"
                                      ? Tokens.monoFont : Tokens.defaultFont
                                readOnly: field.derived
                                color: readOnly ? Tokens.secondaryText(Kirigami.Theme) : Kirigami.Theme.textColor
                                rightPadding: editButton.visible ? editButton.width + Kirigami.Units.smallSpacing : leftPadding
                                placeholderText: field.placeholder
                                text: field.shown
                                onTextChanged: if (!readOnly && text !== field.shown) form.setValue(field.fieldId, text)
                                QQC2.ToolButton {
                                    id: editButton
                                    objectName: visible ? "edit-" + field.fieldId : ""
                                    visible: field.derived
                                    anchors.right: parent.right
                                    anchors.verticalCenter: parent.verticalCenter
                                    height: parent.height - Kirigami.Units.smallSpacing
                                    width: height
                                    icon.name: "document-edit"
                                    display: QQC2.AbstractButton.IconOnly
                                    text: field.modelData.derived ? BackendTexts.providerText(field.modelData.derived.edit) : ""
                                    QQC2.ToolTip.text: text
                                    QQC2.ToolTip.visible: hovered
                                    onClicked: {
                                        form.takeOver(field.fieldId)
                                        textInput.forceActiveFocus()
                                    }
                                }
                            }
                            QQC2.Button {
                                visible: field.type === "path"
                                implicitHeight: Tokens.controlHeightLarge
                                icon.name: "document-open-folder"
                                text: i18nc("@action:button", "Choose…")
                                onClicked: folderDialog.open()
                                FolderDialog {
                                    id: folderDialog
                                    onAccepted: form.setValue(field.fieldId, decodeURIComponent(selectedFolder.toString().replace(/^file:\/\//, "")))
                                }
                            }
                        }
                        Kirigami.PasswordField {
                            objectName: field.type === "password" ? "field-" + field.fieldId : ""
                            Layout.fillWidth: true
                            visible: field.type === "password"
                            implicitHeight: Tokens.controlHeightLarge
                            font: field.modelData.monospace ? Tokens.monoFont : Tokens.defaultFont
                            placeholderText: form.editing && form.stored(field.fieldId) ? i18nc("@info:placeholder", "Unchanged")
                                                                                        : field.placeholder
                            text: field.shown
                            onTextChanged: if (text !== field.shown) form.setValue(field.fieldId, text)
                        }
                        QQC2.CheckBox {
                            objectName: visible ? "clear-" + field.fieldId : ""
                            visible: !!field.modelData.clear && form.editing && form.stored(field.fieldId)
                            text: field.modelData.clear ? BackendTexts.providerText(field.modelData.clear) : ""
                            checked: !!form.clears[field.fieldId]
                            onToggled: form.setClear(field.fieldId, checked)
                        }
                        QQC2.TextField {
                            objectName: field.type === "number" ? "field-" + field.fieldId : ""
                            Layout.preferredWidth: Kirigami.Units.gridUnit * 8
                            implicitHeight: Tokens.controlHeightLarge
                            visible: field.type === "number"
                            inputMethodHints: Qt.ImhDigitsOnly
                            validator: IntValidator { bottom: 0 }
                            placeholderText: field.placeholder
                            // The backend fills in a default (a port): 0 reads as "none given".
                            text: typeof field.value === "number" && field.value !== 0 ? String(field.value) : ""
                            onTextEdited: form.setValue(field.fieldId, text === "" ? undefined : parseInt(text, 10))
                        }
                        QQC2.CheckBox {
                            objectName: field.type === "bool" ? "field-" + field.fieldId : ""
                            visible: field.type === "bool"
                            text: BackendTexts.providerText(field.modelData.label)
                            checked: field.value === true
                            onToggled: form.setValue(field.fieldId, checked)
                        }
                        QQC2.TextArea {
                            objectName: field.type === "pem" ? "field-" + field.fieldId : ""
                            Layout.fillWidth: true
                            Layout.preferredHeight: Kirigami.Units.gridUnit * 5
                            visible: field.type === "pem"
                            font: Tokens.monoFont
                            wrapMode: TextEdit.WrapAnywhere
                            placeholderText: field.modelData.secret && form.editing && form.stored(field.fieldId)
                                             ? i18nc("@info:placeholder", "Stored – paste a new one to replace it")
                                             : field.placeholder || (field.modelData.secret ? "" : "-----BEGIN CERTIFICATE-----")
                            text: field.shown
                            onTextChanged: if (text !== field.shown) form.setValue(field.fieldId, text)
                        }
                        // A secret taken from a file: the backend reads it on test and save.
                        RowLayout {
                            Layout.fillWidth: true
                            visible: !!field.modelData.secret && !!field.modelData.fromFile
                            QQC2.Button {
                                objectName: parent.visible ? "fromFile-" + field.fieldId : ""
                                icon.name: "document-open"
                                text: field.modelData.fromFile ? BackendTexts.providerText(field.modelData.fromFile) : ""
                                onClicked: fileDialog.open()
                                FileDialog {
                                    id: fileDialog
                                    fileMode: FileDialog.OpenFile
                                    onAccepted: form.setFile(field.fieldId, decodeURIComponent(selectedFile.toString().replace(/^file:\/\//, "")))
                                }
                            }
                            QQC2.Label {
                                objectName: visible ? "file-" + field.fieldId : ""
                                visible: form.files[field.fieldId] !== undefined
                                Layout.fillWidth: true
                                elide: Text.ElideMiddle
                                text: visible ? i18n("Read from %1 on test and save", form.files[field.fieldId]) : ""
                            }
                            QQC2.ToolButton {
                                objectName: visible ? "unfile-" + field.fieldId : ""
                                visible: form.files[field.fieldId] !== undefined
                                icon.name: "edit-clear"
                                display: QQC2.AbstractButton.IconOnly
                                text: i18nc("@action:button", "Do not read the file")
                                QQC2.ToolTip.text: text
                                QQC2.ToolTip.visible: hovered
                                onClicked: form.setFile(field.fieldId, "")
                            }
                        }
                        // A pin: what the user trusted after a test, by its fingerprint.
                        RowLayout {
                            id: pinRow
                            readonly property var pin: field.type === "pin" ? form.pinOf(field.fieldId) : undefined
                            Layout.fillWidth: true
                            visible: field.type === "pin"
                            QQC2.Label {
                                objectName: field.type === "pin" ? "field-" + field.fieldId : ""
                                Layout.fillWidth: true
                                font: pinRow.pin ? Tokens.monoFont : Tokens.defaultFont
                                elide: Text.ElideMiddle
                                color: pinRow.pin ? Kirigami.Theme.textColor : Tokens.secondaryText(Kirigami.Theme)
                                text: pinRow.pin ? pinRow.pin.fingerprint : i18n("None yet: testing the connection asks whether to trust the server.")
                            }
                            QQC2.Button {
                                objectName: visible ? "forget-" + field.fieldId : ""
                                visible: !!pinRow.pin && !!field.modelData.clear
                                text: field.modelData.clear ? BackendTexts.providerText(field.modelData.clear) : ""
                                onClicked: form.setValue(field.fieldId, undefined)
                            }
                        }
                        // A sign-in: the account signed in as (the backend's
                        // settings), the button, and while the browser is out
                        // the address and a place for a code.
                        ColumnLayout {
                            id: signInBox
                            readonly property string account: field.type === "signIn"
                                                              ? String(form.getPath(form.resolved, field.fieldId) || field.value || "") : ""
                            readonly property bool waiting: form.signInFlow !== null
                            Layout.fillWidth: true
                            visible: field.type === "signIn"
                            spacing: Kirigami.Units.smallSpacing
                            RowLayout {
                                Layout.fillWidth: true
                                QQC2.Label {
                                    objectName: field.type === "signIn" ? "field-" + field.fieldId : ""
                                    Layout.fillWidth: true
                                    elide: Text.ElideRight
                                    color: signInBox.account ? Kirigami.Theme.textColor : Kirigami.Theme.disabledTextColor
                                    text: signInBox.account || i18n("Not signed in")
                                }
                                QQC2.Button {
                                    objectName: field.type === "signIn" ? "signIn-" + field.fieldId : ""
                                    icon.name: "internet-services"
                                    enabled: !signInBox.waiting
                                    text: signInBox.account ? i18nc("@action:button", "Sign In Again")
                                                            : field.modelData.action ? BackendTexts.providerText(field.modelData.action) : ""
                                    onClicked: form.startSignIn()
                                }
                            }
                            ColumnLayout {
                                Layout.fillWidth: true
                                visible: signInBox.waiting
                                RowLayout {
                                    Layout.fillWidth: true
                                    QQC2.BusyIndicator {
                                        running: signInBox.waiting
                                        implicitWidth: Kirigami.Units.iconSizes.small
                                        implicitHeight: implicitWidth
                                    }
                                    QQC2.Label {
                                        Layout.fillWidth: true
                                        wrapMode: Text.Wrap
                                        text: i18n("Waiting for the sign-in in the browser. If no browser opened, open this address:")
                                    }
                                    QQC2.Button {
                                        objectName: signInBox.waiting && field.type === "signIn" ? "signInCancel" : ""
                                        text: i18nc("@action:button", "Cancel")
                                        onClicked: form.cancelSignIn()
                                    }
                                }
                                QQC2.TextField {
                                    objectName: signInBox.waiting && field.type === "signIn" ? "signInUrl" : ""
                                    Layout.fillWidth: true
                                    implicitHeight: Tokens.controlHeightLarge
                                    readOnly: true
                                    font: Tokens.monoFont
                                    text: form.signInFlow ? form.signInFlow.url : ""
                                }
                                RowLayout {
                                    Layout.fillWidth: true
                                    visible: !!form.signInFlow && form.signInFlow.modes.indexOf("code") >= 0
                                    QQC2.TextField {
                                        id: signInCode
                                        objectName: signInBox.waiting && field.type === "signIn" ? "signInCode" : ""
                                        Layout.fillWidth: true
                                        implicitHeight: Tokens.controlHeightLarge
                                        placeholderText: i18nc("@info:placeholder", "Or paste the code or address the service shows")
                                    }
                                    QQC2.Button {
                                        objectName: signInBox.waiting && field.type === "signIn" ? "signInComplete" : ""
                                        enabled: signInCode.text.trim() !== ""
                                        text: i18nc("@action:button", "Use Code")
                                        onClicked: form.completeSignIn(signInCode.text)
                                    }
                                }
                            }
                            MessageBanner {
                                objectName: visible ? "accountChanged" : ""
                                Layout.fillWidth: true
                                visible: field.type === "signIn" && form.accountChanged
                                tone: "warning"
                                text: i18n("This is another account than the one the connection used: it may reach other files and folders.")
                            }
                            QQC2.Label {
                                objectName: visible ? "signInError" : ""
                                Layout.fillWidth: true
                                visible: field.type === "signIn" && form.signInError !== ""
                                color: Kirigami.Theme.negativeTextColor
                                wrapMode: Text.Wrap
                                text: form.signInError
                            }
                        }
                        QQC2.ComboBox {
                            readonly property var choices: field.modelData.choices || []
                            objectName: field.type === "choice" && !field.modelData.editable ? "field-" + field.fieldId : ""
                            Layout.fillWidth: true
                            implicitHeight: Tokens.controlHeightLarge
                            visible: field.type === "choice" && !field.modelData.editable
                            model: choices.map(c => BackendTexts.providerText(c.label))
                            currentIndex: choices.findIndex(c => c.id === field.value)
                            onActivated: index => form.setValue(field.fieldId, choices[index].id)
                        }
                        // A choice that also takes a value typed in: the
                        // value is the id of the choice shown, or the text.
                        QQC2.ComboBox {
                            id: editableChoice
                            readonly property var choices: field.modelData.choices || []
                            property bool ready: false
                            objectName: field.type === "choice" && field.modelData.editable ? "field-" + field.fieldId : ""
                            Layout.fillWidth: true
                            implicitHeight: Tokens.controlHeightLarge
                            visible: field.type === "choice" && !!field.modelData.editable
                            editable: true
                            model: choices.map(c => BackendTexts.providerText(c.label))
                            function parse(text) {
                                const t = text.trim()
                                const i = find(t)
                                return i >= 0 ? choices[i].id : t
                            }
                            function show(v) {
                                const i = choices.findIndex(c => c.id === v)
                                currentIndex = i
                                if (i < 0)
                                    editText = typeof v === "string" ? v : ""
                            }
                            onActivated: index => form.setValue(field.fieldId, choices[index].id)
                            onAccepted: form.setValue(field.fieldId, parse(editText))
                            onEditTextChanged: if (ready && parse(editText) !== field.value) form.setValue(field.fieldId, parse(editText))
                            Component.onCompleted: {
                                if (field.modelData.editable)
                                    show(field.value)
                                ready = true
                            }
                            Connections {
                                target: field
                                enabled: !!field.modelData.editable
                                function onValueChanged() {
                                    if (editableChoice.parse(editableChoice.editText) !== field.value)
                                        editableChoice.show(field.value)
                                }
                            }
                        }
                        HintLabel {
                            objectName: visible ? "hint-" + field.fieldId : ""
                            Layout.fillWidth: true
                            visible: field.showError || field.derived
                            text: field.showError ? BackendTexts.detail(field.error, form.errorParamsOf(field.fieldId))
                                                  : field.modelData.derived ? BackendTexts.providerText(field.modelData.derived.hint) : ""
                            color: field.showError ? Kirigami.Theme.negativeTextColor : Tokens.secondaryText(Kirigami.Theme)
                        }
                        MessageBanner {
                            objectName: visible ? "warning-" + field.fieldId : ""
                            Layout.fillWidth: true
                            visible: !!field.modelData.warning && field.value === true
                            tone: "warning"
                            text: field.modelData.warning ? BackendTexts.providerText(field.modelData.warning) : ""
                        }
                    }
                }
            }

            // Where this client keeps secrets: under a titled section that has one.
            RowLayout {
                objectName: visible ? "secretsNote" : ""
                visible: !!group.modelData.title && !group.modelData.collapsed && group.modelData.fields.some(f => f.secret)
                Layout.fillWidth: true
                spacing: Tokens.spacing
                Kirigami.Icon {
                    source: "object-locked"
                    color: Kirigami.Theme.positiveTextColor
                    implicitWidth: Tokens.iconSize
                    implicitHeight: implicitWidth
                }
                HintLabel {
                    Layout.fillWidth: true
                    text: i18n("The secret is stored in KWallet / GNOME Keyring, never in files or logs.")
                }
            }
        }
    }
}
