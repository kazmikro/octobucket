// SPDX-License-Identifier: Apache-2.0
.pragma library

// QML enums (Locale.*) are not visible in a .pragma library script, so the
// QLocale values are spelled out.
const DataSizeTraditionalFormat = 2 // QLocale::DataSizeTraditionalFormat
const ShortFormat = 1 // QLocale::ShortFormat

// Human readable byte size in the current locale ("1.8 GB").
function size(bytes) {
    if (bytes === undefined || bytes === null || bytes < 0)
        return "—"
    if (bytes < 1024) // Qt's word forms ("0 байты") read oddly; the unit symbol doesn't
        return Number(bytes).toLocaleString(Qt.locale(), "f", 0) + " B"
    return Qt.locale().formattedDataSize(bytes, 1, DataSizeTraditionalFormat)
}

// Date/time in the locale's short format; "—" for invalid dates.
function dateTime(d) {
    if (!d || isNaN(d.getTime()) || d.getFullYear() < 1980)
        return "—"
    return Qt.locale().toString(d, ShortFormat)
}

// The time of day of an RFC 3339 instant in the locale's short format
// ("14:05"); "" for none.
function time(iso) {
    const d = iso ? new Date(iso) : null
    if (!d || isNaN(d.getTime()))
        return ""
    return d.toLocaleTimeString(Qt.locale(), ShortFormat)
}

// A day the backend sends as YYYY-MM-DD (UTC), in the locale's short date
// format; "" for none.
function day(ymd) {
    if (!ymd)
        return ""
    return new Date(ymd + "T12:00:00Z").toLocaleDateString(Qt.locale(), ShortFormat)
}

// Last path segment of a key ("a/b/c.txt" → "c.txt", "a/b/" → "b").
function baseName(key) {
    const k = key.endsWith("/") ? key.slice(0, -1) : key
    return k.substring(k.lastIndexOf("/") + 1)
}

function isHttpUrl(s) {
    return /^https?:\/\/[^\/\s:]+(:\d+)?(\/\S*)?$/.test(s)
}

// A key fingerprint as groups of four: "7F3A 91C2 0B4E D615".
function fingerprint(hex) {
    return (hex || "").toUpperCase().replace(/(.{4})(?=.)/g, "$1 ")
}
