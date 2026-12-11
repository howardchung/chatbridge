# Chatbridge

A self-contained, single-binary Go service that relays messages, formatting, and media bidirectionally between **Discord**, **Facebook Messenger**, and **Signal**—with **no external Matrix homeserver**.

## Architecture

Chatbridge embeds the three open-source Mautrix `bridgev2` Go connectors directly into one process and replaces the Matrix homeserver side with an in-memory `bridgev2.MatrixConnector`:

- **Discord:** `go.mau.fi/mautrix-discord` (`megadiscord` branch)
- **Messenger:** `go.mau.fi/mautrix-meta`
- **Signal:** `go.mau.fi/mautrix-signal` (linked against prebuilt `lib/libsignal_ffi.a.gz`)

When a bridge receives a message on one platform, it passes the event to `RelayMatrixConnector`, which formats the sender/source prefix (e.g., `Alice (Signal): ...`), applies any `redactSenders` rules, and queues the event directly onto the paired chat's target bridge in memory.

### Memory & Storage Footprint
- **Media:** Never written to persistent disk—held in an ephemeral in-memory cache (`internal/relay/media.go`) with a 2-minute TTL while being re-uploaded to the destination platform.
- **Event cache:** Capped to the 500 most recent events in memory (`internal/relay/connector.go`).
- **SQLite databases (`data/{discord,meta,signal}.db`):** Store platform sessions, encryption keys, synced portals, and users. An hourly background job prunes `message` metadata rows older than 24 hours so database size stays bounded.

## Project Layout

| Path | Description |
| :--- | :--- |
| `cmd/chatbridge/main.go` | Entry point: seeds `DATA_DIR` on first boot, starts the relay hub and HTTP server, handles graceful shutdown |
| `internal/relay/connector.go` | Custom in-memory `bridgev2.MatrixConnector` & `bridgev2.MatrixAPI`, message formatting and redaction |
| `internal/relay/hub.go` | Initializes/starts all 3 bridges, routes relayed messages, syncs Discord/Signal portals, runs hourly DB pruning |
| `internal/relay/media.go` | Ephemeral in-memory media store (2-minute TTL) |
| `internal/relay/state.go` | Loads/saves `forwards.json` (`forwards` pairs and `redactSenders`) |
| `internal/web/server.go` | Control panel APIs (`/api/status`, `/api/sync`, `/api/auth/*`, `/api/forwards`, `/api/redact`) and optional Basic Auth guard |
| `internal/relay/github.go` | Commits `forwards.json` changes to GitHub via the Contents API when `GITHUB_TOKEN` is set |
| `web/setup.html` | Static control panel UI (served from disk—editable without rebuilding the Go binary) |
| `forwards.json` | Chat forwarding pairs (`platform:<nativeId>`) and top-level `redactSenders` list |
| `lib/libsignal_ffi.a.gz` | Prebuilt `libsignal-ffi` static archive reused by Docker and local builds (avoids rebuilding Rust) |
| `scripts/build.sh` | Local build script (`./chatbridge`) |
| `Dockerfile` | Multi-stage build (`golang:1-bookworm` → `debian:bookworm-slim`) for Dokku |

## Configuration

### `forwards.json`
Pairs use permanent native platform IDs (`discord:<channelId>`, `meta:<threadId>`, `signal:<groupId>`), and `redactSenders` hides message contents from specific user IDs (`<Name> (<Source>) sent a message.`):

```json
{
  "redactSenders": [
    "signal:c5009701-43b0-4a6a-875a-204b140019d1"
  ],
  "forwards": [
    {
      "id": "example-pair",
      "roomA": "meta:1234567890123456",
      "roomB": "discord:987654321098765432"
    }
  ]
}
```

### Environment Variables

| Variable | Default | Description |
| :--- | :--- | :--- |
| `PORT` | `3000` | HTTP port for `/setup`, `/api/*`, and `/health` |
| `DATA_DIR` | `./data` | Directory for `discord.db`, `meta.db`, and `signal.db` |
| `SEED_DATA_DIR` | *(unset)* | Optional directory of seed `*.db` files copied into `DATA_DIR` only if missing on first boot |
| `FORWARDS_FILE` | `./forwards.json` | Path to forwarding & redaction config |
| `SETUP_HTML` | `web/setup.html` | Path to the static setup UI HTML file |
| `SETUP_PASSWORD` | *(unset)* | When set, protects `/`, `/setup`, and `/api/*` with HTTP Basic Auth (leaves `/health` open) |
| `GITHUB_TOKEN` | *(unset)* | When set, every `forwards.json` change is also committed to GitHub (tagged `[skip ci]`). Needs Contents read/write on the repo (fine-grained PAT) or `repo` scope (classic PAT). Falls back to `GH_TOKEN` |
| `GITHUB_REPO` | `howardchung/chatbridge` | `owner/repo` that receives `forwards.json` commits |
| `GITHUB_BRANCH` | `master` | Branch to commit `forwards.json` to |
| `GITHUB_FORWARDS_PATH` | `forwards.json` | Path of the config file inside `GITHUB_REPO` |

## Local Development

```bash
# Build ./chatbridge (reuses lib/libsignal_ffi.a; ~10s incremental)
./scripts/build.sh

# Run locally
./chatbridge
```

Open **`http://localhost:3000/setup`** to:
- Connect **Discord**, **Messenger**, and **Signal**
- Sync and pair chats
- Manage **Redacted Users**
- Pair chats / manage redacted users — changes save to `forwards.json` locally and, when `GITHUB_TOKEN` is set, are automatically committed to GitHub (commit message tagged `[skip ci]`)

> **Note:** Do not run local dev and production simultaneously with the same `signal.db` / `meta.db`—Signal and Messenger E2EE ratchets will desync if two instances share one linked device.

## Dokku Deployment

On the Dokku server:

```bash
dokku apps:create chatbridge
dokku storage:ensure-directory chatbridge
dokku storage:mount chatbridge /var/lib/dokku/data/storage/chatbridge:/data
dokku config:set chatbridge SETUP_PASSWORD="your-strong-password"
dokku config:set chatbridge GITHUB_TOKEN="your-fine-grained-pat"
dokku builder:set chatbridge selected dockerfile
dokku ports:set chatbridge http:80:5000
```

Deploy from your local machine:

```bash
git push dokku master
```

On first boot, any `data/*.db` files present in `/app/seed-data/` are copied into the persistent `/data/` volume only if they don't already exist. The databases contain platform credentials, so they are **not committed to git** (gitignored) — either log in fresh via the setup panel on first boot, or supply seed databases locally outside of git; live ratcheted keys then persist in the volume across deploys.

### Deploying seed databases to Dokku only

Dokku deploys are git pushes, so to ship the seed databases in a deploy without ever pushing them to GitHub, they travel on a local dokku-only branch (`dokku-deploy` = `master` + the DB files) that is pushed **only** to the dokku remote, as its `master`:

```bash
git switch dokku-deploy
git merge master                                        # bring in the latest code
git add -f data/*.db && git commit -m "Update seed databases"  # only if the DBs changed
git push --force dokku dokku-deploy:master              # deploys; GitHub untouched
git switch master
```

Never push `dokku-deploy` (or a refspec pointing at it) to `origin`.
