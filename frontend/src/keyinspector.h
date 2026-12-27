// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QObject>
#include <QUrl>
#include <QtQml/qqmlregistration.h>

// Reads SSE-C key files into text and copies fingerprints; what a key text
// is worth (encoding, length, fingerprint) is the backend's key.check.
class KeyInspector : public QObject
{
    Q_OBJECT
    QML_ELEMENT
    QML_SINGLETON

public:
    using QObject::QObject;

    // Reads a key file: printable text as it is (trimmed), any other
    // content (a raw key) as base64. Returns "" for a file too large to be
    // a key or one that cannot be read.
    Q_INVOKABLE static QString readKeyFile(const QUrl &file);

    Q_INVOKABLE static void copyToClipboard(const QString &text);
};
