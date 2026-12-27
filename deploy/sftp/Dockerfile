# OpenSSH for the SFTP test environment: SFTP only (no shell, no
# forwarding), password and public key logins.
FROM docker.io/library/alpine:3.22
RUN apk add --no-cache openssh-server~10.0 tini
COPY sshd_config /etc/ssh/sshd_config
COPY entrypoint.sh /entrypoint.sh
EXPOSE 22
ENTRYPOINT ["/sbin/tini", "--", "/bin/sh", "/entrypoint.sh"]
CMD ["/usr/sbin/sshd", "-D", "-e"]
