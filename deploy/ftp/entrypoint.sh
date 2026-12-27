#!/bin/sh
# Creates the test user (FTP_USER / FTP_PASS) with its home on the tmpfs.
set -eu
if ! id "$FTP_USER" >/dev/null 2>&1; then
  adduser -D -h "/srv/ftp/$FTP_USER" -s /sbin/nologin "$FTP_USER"
  echo "$FTP_USER:$FTP_PASS" | chpasswd
  # vsftpd and proftpd check the shell against /etc/shells.
  grep -qx /sbin/nologin /etc/shells || echo /sbin/nologin >> /etc/shells
fi
mkdir -p "/srv/ftp/$FTP_USER"
chown "$FTP_USER:$FTP_USER" "/srv/ftp/$FTP_USER"
mkdir -p /run/proftpd
exec "$@"
