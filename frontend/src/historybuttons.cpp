// SPDX-License-Identifier: Apache-2.0
#include "historybuttons.h"

#include <QMouseEvent>
#include <QQuickWindow>

#include <algorithm>

HistoryButtons::HistoryButtons(QQuickItem *parent)
    : QQuickItem(parent)
{
}

HistoryButtons::~HistoryButtons()
{
    watch(nullptr);
}

void HistoryButtons::itemChange(ItemChange change, const ItemChangeData &value)
{
    if (change == ItemSceneChange) {
        watch(value.window);
    }
    QQuickItem::itemChange(change, value);
}

void HistoryButtons::watch(QQuickWindow *window)
{
    if (m_window == window) {
        return;
    }
    if (m_window) {
        m_window->removeEventFilter(this);
    }
    m_window = window;
    if (m_window) {
        m_window->installEventFilter(this);
    }
}

// The overlay of QQuickApplicationWindow holds every open popup; it is only
// reachable as a property without the private Qt Quick Templates headers.
bool HistoryButtons::onPopup(QQuickWindow *window, QPointF scenePos) const
{
    auto *overlay = window->property("overlay").value<QQuickItem *>();
    if (!overlay) {
        return false;
    }
    const QPointF pos = overlay->mapFromScene(scenePos);
    const auto children = overlay->childItems();
    return std::any_of(children.cbegin(), children.cend(), [pos, overlay](QQuickItem *child) {
        return child->isVisible() && child->contains(child->mapFromItem(overlay, pos));
    });
}

bool HistoryButtons::eventFilter(QObject *watched, QEvent *event)
{
    if (event->type() != QEvent::MouseButtonPress || watched != m_window || !isEnabled() || !isVisible()) {
        return false;
    }
    const auto *mouse = static_cast<QMouseEvent *>(event);
    if (mouse->button() != Qt::BackButton && mouse->button() != Qt::ForwardButton) {
        return false;
    }
    if (onPopup(m_window, mouse->scenePosition())) {
        return false;
    }
    if (mouse->button() == Qt::BackButton) {
        Q_EMIT backRequested();
    } else {
        Q_EMIT forwardRequested();
    }
    return false; // menus open elsewhere still close on it
}
