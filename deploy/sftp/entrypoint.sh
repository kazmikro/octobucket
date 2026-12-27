#!/bin/sh
# Creates the test user (SFTP_USER / SFTP_PASS) with its home on the tmpfs,
# installs the host keys named in HOST_KEYS (files of /keys) and lets every
# client key of /keys (client_*.pub) log in as the user.
set -eu
if ! id "$SFTP_USER" >/dev/null 2>&1; then
  adduser -D -h "/home/$SFTP_USER" -s /sbin/nologin "$SFTP_USER"
  echo "$SFTP_USER:$SFTP_PASS" | chpasswd
fi
mkdir -p "/home/$SFTP_USER"
chown "$SFTP_USER:$SFTP_USER" "/home/$SFTP_USER"
mkdir -p /etc/ssh/sshd_config.d /etc/ssh/authorized_keys
: > /etc/ssh/sshd_config.d/hostkeys.conf
for k in $HOST_KEYS; do
  install -m 600 "/keys/$k" "/etc/ssh/$k"
  echo "HostKey /etc/ssh/$k" >> /etc/ssh/sshd_config.d/hostkeys.conf
done
cat /keys/client_*.pub > "/etc/ssh/authorized_keys/$SFTP_USER"
chmod 644 "/etc/ssh/authorized_keys/$SFTP_USER"
exec "$@"
