// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QObject>
#include <QTimer>
#include <QtQml/qqmlregistration.h>

// Signals idle() once no key, mouse or touch input reached the application
// for `minutes` (0 = never). It measures the use of Octobucket, not of the
// desktop: working in another window for that long counts as idle too.
class IdleWatcher : public QObject
{
    Q_OBJECT
    QML_ELEMENT
    Q_PROPERTY(int minutes READ minutes WRITE setMinutes NOTIFY minutesChanged)

public:
    explicit IdleWatcher(QObject *parent = nullptr);
    ~IdleWatcher() override;

    int minutes() const { return m_minutes; }
    void setMinutes(int minutes);
    // Tests shorten a minute.
    void setMinuteMs(int ms);

Q_SIGNALS:
    void minutesChanged();
    void idle();

protected:
    bool eventFilter(QObject *watched, QEvent *event) override;

private:
    void restart();

    QTimer m_timer;
    int m_minutes = 0;
    int m_minuteMs = 60 * 1000;
};
