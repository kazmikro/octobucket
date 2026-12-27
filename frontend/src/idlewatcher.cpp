// SPDX-License-Identifier: Apache-2.0
#include "idlewatcher.h"

#include <QCoreApplication>
#include <QEvent>

IdleWatcher::IdleWatcher(QObject *parent)
    : QObject(parent)
{
    m_timer.setSingleShot(true);
    connect(&m_timer, &QTimer::timeout, this, &IdleWatcher::idle);
    QCoreApplication::instance()->installEventFilter(this);
}

IdleWatcher::~IdleWatcher()
{
    if (QCoreApplication::instance()) {
        QCoreApplication::instance()->removeEventFilter(this);
    }
}

void IdleWatcher::setMinutes(int minutes)
{
    if (minutes == m_minutes) {
        return;
    }
    m_minutes = minutes;
    restart();
    Q_EMIT minutesChanged();
}

void IdleWatcher::setMinuteMs(int ms)
{
    m_minuteMs = ms;
    restart();
}

void IdleWatcher::restart()
{
    if (m_minutes <= 0) {
        m_timer.stop();
        return;
    }
    m_timer.start(m_minutes * m_minuteMs);
}

bool IdleWatcher::eventFilter(QObject *watched, QEvent *event)
{
    switch (event->type()) {
    case QEvent::KeyPress:
    case QEvent::MouseButtonPress:
    case QEvent::MouseMove:
    case QEvent::Wheel:
    case QEvent::TouchBegin:
        restart();
        break;
    default:
        break;
    }
    return QObject::eventFilter(watched, event);
}
