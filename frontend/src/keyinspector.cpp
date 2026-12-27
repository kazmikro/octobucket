// SPDX-License-Identifier: Apache-2.0
#include "keyinspector.h"

#include <algorithm>

#include <QClipboard>
#include <QFile>
#include <QGuiApplication>

namespace
{
constexpr qint64 MaxKeyFileSize = 4096;

bool isText(const QByteArray &data)
{
    return std::all_of(data.cbegin(), data.cend(), [](char c) {
        const auto u = static_cast<unsigned char>(c);
        return (u >= 0x20 && u < 0x7f) || u == '\t' || u == '\n' || u == '\r';
    });
}
} // namespace

QString KeyInspector::readKeyFile(const QUrl &file)
{
    QFile f(file.isLocalFile() ? file.toLocalFile() : file.toString());
    if (!f.open(QIODevice::ReadOnly) || f.size() > MaxKeyFileSize) {
        return {};
    }
    QByteArray data = f.readAll();
    if (data.startsWith("\xEF\xBB\xBF")) {
        data.remove(0, 3);
    }
    if (!isText(data)) {
        return QString::fromLatin1(data.toBase64());
    }
    return QString::fromLatin1(data).trimmed();
}

void KeyInspector::copyToClipboard(const QString &text)
{
    if (QClipboard *c = QGuiApplication::clipboard()) {
        c->setText(text);
    }
}
