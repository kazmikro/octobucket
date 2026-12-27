# FTP test environment

```sh
make ftp-up      # build images (first run only), start
make ftp-reset   # wipe (data is on tmpfs) and start again
make ftp-down
```

Two different servers, so that FTP → FTP sync runs between servers that behave
differently.

| Service | Server  | Address               | Notes |
|---------|---------|-----------------------|-------|
| `ftp-a` | ProFTPD | 127.0.0.1:19021       | plain FTP and explicit TLS (`AUTH TLS`); MLSD, MFMT, `SITE CPFR/CPTO` |
|         |         | 127.0.0.1:19990       | implicit TLS |
|         |         | 127.0.0.1:19023       | plain FTP, `ShowSymlinks off`: a link to a folder is listed as that folder |
| `ftp-b` | vsftpd  | 127.0.0.1:19022       | plain FTP; no MLSD (LIST only), sets times with `MDTM <time> <path>` |

Passive ports: 19100–19119 and 19140–19149 (`ftp-a`), 19120–19139 (`ftp-b`). TLS uses the
self-signed certificate of `deploy/ftp/certs` (`make ftp-certs`, made by `make ftp-up`; nothing of the MinIO stand is needed).

User on both servers (throwaway test value): `octo` / `octo-ftp-secret-0001`.

FTP has no command to make a symbolic link: the tests of links make them in the
containers (`docker exec`, under `/srv/ftp/octo`), and skip where they cannot.
