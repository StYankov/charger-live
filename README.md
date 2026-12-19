# Charger Live sync service

This directory is a standalone Docker Compose package for one personal Garage. Every enrolled device can read all vehicle profiles, recordings, diagnostic evidence, VINs and raw responses. The service has no Bluetooth or vehicle control endpoints. It never approves or initiates a reset.

## Install behind a host reverse proxy

Use a VPS with Docker Engine and Compose v2. Point a dedicated DNS name at the proxy. Permit inbound web traffic to the proxy only. PostgreSQL has no published port. The API listens on host loopback port 18766 by default. Keep the database network private.

1. On a separate trusted machine install [age](https://age-encryption.org/) and run `age-keygen -o charger-backup.key`. Keep that private key offline with a recovery copy. Copy only its public recipient to the VPS.
2. Clone the repository on the VPS and prepare the local configuration.

```sh
git clone https://github.com/StYankov/charger-live.git
cd charger-live
umask 077
cp .env.example .env
mkdir -p backups
chmod 700 backups
openssl rand -hex 32
```

3. Set three separate random passwords in `.env`, running the generator separately for each. Set `AGE_RECIPIENT` to the public recipient. The initialization script creates the database owner, a restricted API role and a read-only backup role on first startup of an empty volume. Editing the environment later does not change existing database passwords.
4. Start and check the service.

```sh
docker compose config --quiet
docker compose up -d --build
docker compose ps
docker compose logs --tail 10 backup
```

5. Merge [Caddyfile.example](Caddyfile.example) into the host Caddy configuration, substituting your domain and port. Validate the configuration and reload Caddy. For an existing Nginx TLS virtual host with a trusted certificate, use the location below. Preserve paths, authentication and the digest header. Disable request body logging and avoid logging credentials. Restrict HTTP to redirects to HTTPS. Clients reject redirects during sync.

```nginx
location /v1/ {
    client_max_body_size 3m;
    proxy_pass http://127.0.0.1:18766;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto https;
    proxy_read_timeout 65s;
}
```

6. Verify that `curl -i 'https://sync.example.com/v1/status?after=0'` returns 401 without a credential. A containerized proxy needs a shared network with the API on port 8080 instead of the host loopback address. Keep the database off the proxy network.

## Device access

Generate a separate one-use code per device. It expires after 15 minutes. Enter the HTTPS origin without a path and the code under **Garage → Enroll and sync**. Re-enrollment of the same installation rotates its token. Neither token nor code is stored in plaintext in PostgreSQL. Devices use Apple Keychain.

```sh
docker compose exec api /api invite
docker compose exec db psql -U charger_owner -d charger -c 'SELECT id,revoked FROM devices'
docker compose exec api /api revoke DEVICE_UUID
```

Match the UUID with the device ID in Garage. Revocation blocks subsequent requests. It cannot erase a local copy. Keep the same server origin and database for this deployment. Moving to a blank server requires re-enrolling every original recording device or restoring a backup.

## Backups and recovery

The backup service streams a custom-format PostgreSQL dump through age on startup and every 24 hours. An encrypted partial file becomes a dated `.dump.age` only after the pipeline succeeds. No automatic pruning runs. Monitor free space and backup age, copy encrypted files off the VPS and rehearse a restore. Store the environment separately in a password manager. Backups include credentials in hashed form. Protect the server and its disks since live data is queryable.

To take an additional backup, wait for the running backup to finish and run `docker compose run --rm --no-deps backup once`. To restore, start a separate installation with a fresh volume, current role passwords and a different loopback port. Keep the original installation intact. Start only its database and create an empty recovery database.

```sh
docker compose up -d db
docker compose exec -T db createdb -U charger_owner charger_recovery
```

Stream from the recovery machine with the private key. Replace the host, working directory and filename. The server receives the plaintext only through SSH.

```sh
set -o pipefail
age -d -i charger-backup.key charger-YYYYMMDDTHHMMSSZ.dump.age |
  ssh operator@host 'cd /srv/charger-recovery && docker compose exec -T db pg_restore -U charger_owner -d charger_recovery --no-owner --no-acl --exit-on-error'
```

Run the following on the recovery installation. Compare the counts with your records and review revoked devices before reconnecting clients. Restoring an older backup can reinstate older access tokens or omit new drives. Generate fresh invitations as needed.

```sh
docker compose exec -T db psql -v ON_ERROR_STOP=1 -U charger_owner -d charger_recovery -f /db/grants.sql
docker compose exec -T db psql -U charger_owner -d charger_recovery -c 'SELECT vehicle,count(*) FROM readings GROUP BY vehicle'
```

Set `PGDATABASE: charger_recovery` on both api and backup in the recovery Compose file. Start them with `docker compose up -d --build` and switch the proxy after verifying the recovered data. Never run two writers against different copies behind one hostname. After restoring an older backup, re-enroll each original recording device in Garage with a new invitation. This resets its sync cursor and rechecks locally recorded drives against the recovered server.

## Protocol and checks

All routes start with `/v1`. POST enrollment exchanges a code and device UUID for a bearer token. All other calls require that token. PUT vehicles by UUID and GET vehicles reconcile versioned profiles. A greater modification timestamp wins. Keep device clocks accurate. Only the recording source can upload its immutable session. Parts contain zlib-compressed JSON with a SHA-256 digest of the original bytes. Measurements use lossless decimal strings on the wire and PostgreSQL double precision in the database.

| Route | Operation |
|---|---|
| POST /enroll | Exchange a code |
| GET /vehicles, PUT /vehicles/{id} | List profiles and update a profile |
| PUT /recordings/{id} | Register metadata and obtain accepted part hashes |
| PUT /recordings/{id}/parts/{n} | Store one validated block with X-Digest |
| POST /recordings/{id}/commit | Verify ordered hashes and sample count, then publish |
| GET /status?after=N | Page through committed manifests in publication order |
| GET /recordings/{id}/parts/{n} | Read a committed compressed block |

The `readings` view excludes unfinished uploads. For example, `SELECT vehicle,key,count(*),min(value),max(value) FROM readings GROUP BY vehicle,key` runs directly in PostgreSQL. The `t` column is epoch milliseconds. Other tables retain metadata and compressed evidence.

Run `go test ./...` and `go vet ./...` from the repository root to check the Go service.
