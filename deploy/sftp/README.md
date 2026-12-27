# SFTP test environment

```sh
make sftp-up     # make the keys (first run only), build the image, start
make sftp-reset  # wipe (data is on tmpfs) and start again
make sftp-down
```

Two OpenSSH servers that offer SFTP only (no shell, no forwarding), so that
the tests see what a hosting provider's SFTP account offers and that rclone
runs no remote commands.

| Service  | Address         | Host keys            |
|----------|-----------------|----------------------|
| `sftp-a` | 127.0.0.1:19222 | Ed25519 and RSA      |
| `sftp-b` | 127.0.0.1:19223 | Ed25519 and ECDSA (other keys than `sftp-a`) |

A connection that trusts a key of `sftp-a` and reaches `sftp-b` meets
another identity: with the same type of key (Ed25519) or without a key of
the pinned type at all (RSA). Pinning the RSA key of `sftp-a`, which a client
would not pick by itself, shows that the client offers only the pinned type.

User on both servers (throwaway test values): `octo` / `octo-sftp-secret-0001`,
logged into its home folder `/home/octo` (on tmpfs). It also logs in with each
client key of `keys/`:

| Key                     | Format             | Passphrase           |
|-------------------------|--------------------|----------------------|
| `client_ed25519`        | OpenSSH            | none                 |
| `client_ed25519_pass`   | OpenSSH, encrypted | `octo-key-pass-0001` |
| `client_rsa_pem`        | PEM (PKCS #1)      | none                 |
| `client_ecdsa_pem_pass` | PEM, encrypted     | `octo-key-pass-0001` |

`make sftp-keys` (run by `make sftp-up`) makes the host and client keys in
`keys/` (not committed); the tests read the public host keys there to
compare fingerprints. Nothing of the other stands is needed.
