// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QPointer>
#include <QQuickItem>
#include <QtQml/qqmlregistration.h>

class QQuickWindow;

// Back/forward mouse buttons anywhere in the window, acted on when pressed.
// A TapHandler waits for the release and gives up once the pointer moves past
// the drag threshold, which a thumb on a side button often makes it do.
// Presses on an open popup (a dialog's dimmer included) are left alone.
class HistoryButtons : public QQuickItem
{
    Q_OBJECT
    QML_ELEMENT

public:
    explicit HistoryButtons(QQuickItem *parent = nullptr);
    ~HistoryButtons() override;

Q_SIGNALS:
    void backRequested();
    void forwardRequested();

protected:
    void itemChange(ItemChange change, const ItemChangeData &value) override;
    bool eventFilter(QObject *watched, QEvent *event) override;

private:
    void watch(QQuickWindow *window);
    bool onPopup(QQuickWindow *window, QPointF scenePos) const;

    QPointer<QQuickWindow> m_window;
};
