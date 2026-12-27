// SPDX-License-Identifier: Apache-2.0
// Objects cut or copied in the browser (Ctrl+X / Ctrl+C), pasted with copy.*
// into another folder. Separate from the system clipboard: it holds a
// selection of a connection, not text.
pragma Singleton
import QtQuick

QtObject {
    property string connectionId: ""
    property string bucket: ""
    // The folder the selection is in.
    property string prefix: ""
    property var keys: []
    property var prefixes: []
    property bool cut: false
    // key or prefix → true
    property var marked: ({})

    readonly property int count: keys.length + prefixes.length

    function put(src, isCut) {
        const m = {}
        for (const k of src.keys.concat(src.prefixes))
            m[k] = true
        connectionId = src.connectionId
        bucket = src.bucket
        prefix = src.prefix
        keys = src.keys
        prefixes = src.prefixes
        cut = isCut
        marked = m
    }

    function clear() {
        keys = []
        prefixes = []
        cut = false
        marked = {}
    }

    // The selection as CopyMoveDialog takes it.
    function source() {
        return { connectionId: connectionId, bucket: bucket, prefix: prefix, keys: keys, prefixes: prefixes }
    }

    // A row to show dimmed: cut and not pasted yet.
    function isCut(connId, bucketName, key) {
        return cut && connId === connectionId && bucketName === bucket && marked[key] === true
    }
}
