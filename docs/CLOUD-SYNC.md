# Cloud sync

Cloud sync is optional replication. The local SQLite database is always the
source of truth; a remote only relays the sync journal between stores.

## Remotes

Remotes live in `remotes.json` in the opencode-mem data directory:

```json
{
  "remotes": [
    { "name": "origin", "url": "https://memory.example.com", "token": "…" }
  ]
}
```

The file holds bearer tokens and is written with mode `0600`.

```sh
opencode-mem remote add origin https://memory.example.com --token "$TOKEN"
opencode-mem remote list
opencode-mem remote remove origin
```

## Running a sync server

```sh
opencode-mem cloud serve --addr 127.0.0.1:8787 --db ~/.local/share/opencode-mem/opencode-mem.db
```

The server listens on loopback by default. Every route except `/health`
requires `Authorization: Bearer <token>`; the token is read from the data
directory's `token` file (created on first use) unless `--token` is given.

### Exposing it beyond loopback

The bearer token and every synced memory travel in the request body, so plain
HTTP on a public interface leaks them. `serve` refuses a non-loopback `--addr`
unless one of these is true:

- `--tls-cert` and `--tls-key` are given (the server terminates TLS itself), or
- `--insecure-http` is passed, for a deployment behind a TLS-terminating proxy.

```sh
# TLS in the server
opencode-mem cloud serve --addr 0.0.0.0:8787 --tls-cert cert.pem --tls-key key.pem

# TLS terminated by a proxy in front of a loopback hop you control
opencode-mem cloud serve --addr 127.0.0.1:8787
```

## Enrolling a client

```sh
opencode-mem cloud enroll https://memory.example.com --name origin --token "$TOKEN"
```

`enroll` checks `/health`, proves the token with a cheap authenticated request,
and saves the remote to `remotes.json`.

## Pushing and pulling

```sh
opencode-mem sync push              # one remote configured
opencode-mem sync push --remote b   # choose when several are configured
opencode-mem sync pull --remote b
opencode-mem sync status            # per-remote state, last error and next retry
```

A push acknowledges mutations for the whole store, so it has exactly one
target: with more than one remote configured, `--remote <name>` is required.
The daemon's autosync follows the same rule: it syncs only the first configured
remote and logs that choice. Pull cursors are per remote (`sync_state`), so a
different remote can still be pulled explicitly.

`opencode-mem export --out DIR` and `opencode-mem import --from DIR` move the same chunked
format by hand (for example through git) without a server.

## Protocol

- `POST /sync/push` accepts `{"chunks":[{"id": "...", "mutations": [...]}]}`.
  Chunk ids are idempotency keys: a chunk already stored is reported as
  `present` instead of being applied twice.
- `GET /sync/pull?since=N&limit=M` returns a bounded page of the journal
  (`limit` defaults to 500, capped at 5000) with `head`, `next_cursor` and
  `has_more`. Page until `has_more` is false.
- `GET /health` is public and reports the database status.

Responses use the envelope `{"ok":true,"data":…}` or
`{"ok":false,"error":{"code":…,"message":…}}`.
