# ctxwire

Lossless request compression for two trusted machines. Point the agent at A.
A sends a compressed body or chunk references over a private tunnel to B.
B verifies the reconstructed bytes and POSTs once to a fixed gateway.
HTTP responses including SSE stream back immediately. No JSON rewriting,
prompt trimming, model selection, KV cache or provider token savings.

Any safe POST path can be forwarded to the configured gateway.
Query strings and end-to-end headers pass through. Host, framing, hop headers
and reserved Ctxwire-Token and Ctxwire-Result are handled by the proxy.
No trailers, upgrades, WebSockets, redirects followed internally or GET APIs.

## Download or build

Download the matching versioned tarball and SHA256SUMS from
[GitHub Releases](https://github.com/8DE4732A/ctxwire/releases).
Use the same version on both machines. For Apple Silicon with v0.1.0

    grep '  ctxwire-v0.1.0-darwin-arm64.tar.gz$' SHA256SUMS | shasum -a 256 -c -
    mkdir ctxwire-v0.1.0
    tar -xzf ctxwire-v0.1.0-darwin-arm64.tar.gz -C ctxwire-v0.1.0
    cd ctxwire-v0.1.0
    shasum -a 256 -c SHA256SUMS
    ./ctxwire -h

Substitute the matching platform below for other systems. The archives
include the executable, README, MIT license and internal checksums.
These experimental builds do not guarantee compatibility with a particular
provider or SDK. The proxy preserves bytes and does not convert protocols.

### Development builds

Sign in to GitHub and open the successful **check** Actions run for the
desired commit. Download the matching artifact for each machine. Use the
same commit on both ends. Artifacts expire after 14 days.

| System | Artifact |
|---|---|
| Apple Silicon | ctxwire-darwin-arm64 |
| Intel Mac | ctxwire-darwin-amd64 |
| Linux x86-64 | ctxwire-linux-amd64 |
| Linux ARM64 | ctxwire-linux-arm64 |

On Apple Silicon, from the directory containing the ZIP, run

    unzip ctxwire-darwin-arm64.zip -d ctxwire-darwin-arm64
    cd ctxwire-darwin-arm64
    shasum -a 256 -c SHA256SUMS
    file ctxwire
    chmod +x ctxwire
    ./ctxwire -h

Expect all checks to pass and a Mach-O arm64 executable. On Linux use
the corresponding ZIP and directory and `sha256sum -c SHA256SUMS`.
ZIP downloads lose executable permissions. Checksums verify integrity
within the bundle. These are CI builds without Apple Developer ID signing
or notarization. If macOS blocks execution, build locally from the reviewed
commit instead of disabling system protections.

To build from source, use Go 1.26.2 or compatible newer Go.

    go build -o ctxwire .

## Run

For a trusted local setup, leave `CTXWIRE_TOKEN` unset or empty on both
machines and run the commands below. All listeners require numeric loopback
addresses. With **token off**, only use a trusted tunnel. Any local process with access to the listener can inspect
statistics or submit requests. Trust local users on both machines and
restrict access to forwarded ports. Between machines use a private,
authenticated, encrypted tunnel such as the SSH forward below.

The optional token protects the server tunnel and both statistics endpoints.
The agent-facing client API remains unauthenticated. Keep supplying your
existing gateway credentials to the agent in either mode.

In a foreground terminal the commands below start serving and show a local
dashboard automatically. Press **q or Ctrl+C to stop that proxy**. Add
`-tui=false` for plain startup logs instead.

On B, opt into **plaintext persistent storage** on a private encrypted volume.
Use a dedicated empty directory per instance, inaccessible to other users.
Replace port 9000 with the existing gateway port.

    ./ctxwire -mode server -target http://127.0.0.1:9000 -cache "$HOME/.ctxwire" -cache-size 1G

The server cache defaults to `1G`. Use a whole number with a case-insensitive
binary suffix (`K`, `M`, `G`, `T` or `KiB`, `MiB`, `GiB`, `TiB`) or plain
decimal digits for bytes. For example, `1G`, `1024M` and `1GiB` are equivalent.
The minimum is `64K` (65536 bytes). The deprecated `-bytes` flag still accepts
its original integer byte count. Specify only one size flag, once.

For a single-machine check run the client on that machine as well.

    ./ctxwire -mode client -target http://127.0.0.1:8788

Set the OpenAI-compatible base URL to http://127.0.0.1:8787/v1 or the
Anthropic base URL to http://127.0.0.1:8787 if the SDK adds /v1 itself.
Continue supplying the gateway credentials as usual.

### Optional shared token

For additional access control, generate one random secret with
`openssl rand -hex 32`. Provision the same value privately as
`CTXWIRE_TOKEN` on A, B and any separate observer before starting them.
Use a secret manager or read it without echoing it in Bash.

    read -rs -p 'Shared ctxwire token: ' CTXWIRE_TOKEN
    echo
    export CTXWIRE_TOKEN

Check for **token on** in startup logs or the dashboard. An empty value
disables the token. A nonempty value must contain at least 32 printable
ASCII characters without whitespace. Invalid settings stop startup.
Wrong or mixed settings return HTTP 401 with no unauthenticated fallback.
Changing the token or switching modes changes the cache namespace and can
cause cold requests. Old chunks remain subject to expiry and eviction.
The token does not encrypt traffic or protect a machine from its own users.

### Different paths on one gateway

Set the server target to the origin alone. Start one client on A.

    # B
    ./ctxwire -mode server -target http://gateway.example:9000 -cache "$HOME/.ctxwire"
    # A
    ./ctxwire -mode client -target http://localhost:8788

Configure each application on A according to the suffix its SDK appends.

| SDK appends | Application base URL | Gateway receives |
|---|---|---|
| `/v1/messages` | `http://127.0.0.1:8787/external/direct/claudecode` | `/external/direct/claudecode/v1/messages` |
| `/responses` | `http://127.0.0.1:8787/external/codex/v1` | `/external/codex/v1/responses` |
| `/chat/completions` | `http://127.0.0.1:8787/external/cline/v1` | `/external/cline/v1/chat/completions` |

With an origin-only target the escaped POST path and raw query pass through
unchanged. No protocol detection or version insertion occurs. Any trusted
caller can now reach **all POST endpoints** on that gateway, so restrict
gateway permissions and keep administrative endpoints separate. Custom
paths appear as `custom` in statistics and dashboards to avoid exposing
private segments. Both proxies must run this version or later.

### Optional shared gateway prefix

On B, set the server target to the fixed gateway base, omitting the endpoint.

    ./ctxwire -mode server -target https://gateway.example/xxxxxxx/yyyyg -cache "$HOME/.ctxwire"

A still sends `POST /v1/chat/completions`. B sends
`POST /xxxxxxx/yyyyg/v1/chat/completions` with the original query string.
The same prefix applies to `/v1/responses` and `/v1/messages`.

One trailing slash is optional. If the last decoded segment is exactly
`v1` (case-sensitive), it is removed from the configured prefix before appending the incoming path, even for non-versioned routes. Thus `/team`,
`/team/`, `/team/v1` and `/team/v1/` produce the same upstream paths.
Other segments, including internal `v1`, `V1` and `v10`, remain in place.
A full endpoint URL would duplicate the endpoint. Safe escapes such as
`/team%20one` are preserved.

Both client and server accept fixed HTTP or HTTPS targets with localhost,
LAN addresses, public IPs or DNS names. No extra flag is required.

    ./ctxwire -mode server -target http://gateway.example:9000/team -cache "$HOME/.ctxwire"
    ./ctxwire -mode client -target http://localhost:8788

**HTTP is plaintext.** The startup warning is informational. Anyone on an
unprotected hop can read or change prompts, responses, API keys and tunnel
tokens. Prefer HTTPS or an authenticated encrypted tunnel. SSH from A to B
does not protect a separate HTTP connection from B to the gateway. Keep
that hop local or protect it separately. The listener still binds only to
numeric loopback addresses. Redirects are never followed by ctxwire.

Target URLs cannot include credentials,
queries, fragments, dot segments, repeated slashes, encoded separators,
backslashes, control characters or decoded percent, semicolon, question
mark or hash characters. Client tunnel and observer targets remain root-only.
Incoming paths have the same safety restrictions as target paths and must
use origin form starting with one slash. Use valid UTF-8 and URL escaping.
The escaped path limit is 4096 bytes excluding the query. The first segment
`_ctxwire` is reserved, including case and escaped variants. Only the exact
local `GET /_ctxwire/stats` is available there. Only POST is forwarded.

## Two machines with frp STCP

Keep frps on the VPS solely as relay. Use authenticated frpc connections to
frps on both machines. Add the following sections to existing TOML configs,
substituting the same private STCP secret. B exposes its SSH service only
via STCP. Restrict SSH to a dedicated key with forwarding limited to
127.0.0.1:8788. Confirm the SSH host key out of band before connecting.

B frpc

```toml
[[proxies]]
name = "ctxwire-ssh"
type = "stcp"
secretKey = "REPLACE_WITH_PRIVATE_RANDOM_VALUE"
localIP = "127.0.0.1"
localPort = 22
```

A frpc

```toml
[[visitors]]
name = "ctxwire-visitor"
type = "stcp"
serverName = "ctxwire-ssh"
secretKey = "REPLACE_WITH_PRIVATE_RANDOM_VALUE"
bindAddr = "127.0.0.1"
bindPort = 6022
```

On A with the verified host key installed for [127.0.0.1]:6022

    ssh -NT -o StrictHostKeyChecking=yes -o ExitOnForwardFailure=yes -p 6022 -L 127.0.0.1:8788:127.0.0.1:8788 tunnel@127.0.0.1

Run the same client command on A. Keep SSH running. Never expose plaintext
ctxwire through frp directly. STCP access control alone is insufficient.
STCP alone does not provide end-to-end confidentiality. Use SSH key
authentication and verified host keys in both token modes to protect URLs,
headers, credentials and cache hints in transit.

## First test through frp

Before connecting a real gateway, use this temporary Python 3 mock on B
with an unused loopback port. It returns only a digest and a final event.
Keep the client, server and SSH forward configured as above with B targeting
the mock. Use a fresh test cache and a fresh client process.

```sh
python3 - <<'PYTHON'
import hashlib, http.server, time
class Mock(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args): pass
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(b"data: " + hashlib.sha256(body).hexdigest().encode() + b"\n\n")
        self.wfile.flush()
        time.sleep(1)
        self.wfile.write(b"data: done\n\n")
http.server.HTTPServer(("127.0.0.1", 9000), Mock).serve_forever()
PYTHON
```

On A, send the same synthetic request twice.

```sh
python3 - <<'PYTHON'
import hashlib, http.client, json, secrets
body = json.dumps({"input": secrets.token_hex(131072), "stream": True}).encode()
for attempt in range(2):
    c = http.client.HTTPConnection("127.0.0.1", 8787, timeout=30)
    c.request("POST", "/v1/responses", body, {"Content-Type": "application/json"})
    r = c.getresponse()
    assert r.status == 200
    assert r.readline() == b"data: " + hashlib.sha256(body).hexdigest().encode() + b"\n"
    print("digest matched", attempt + 1, flush=True)
    assert r.read() == b"\ndata: done\n\n"
    print("stream complete", flush=True)
    c.close()
PYTHON
```

Expect a roughly one-second gap between each digest and completion, a
full frame then a smaller delta, and cache hits on B. Stop the mock and
restart the server with the intended gateway and its own cache. This tests
the actual relay and streaming path without sending a provider request.

## Built-in terminal dashboard

The client shows active and recent requests, compression, prepared frame
sizes and the time and outcome of the last tunnel attempt. An HTTP status
means a response arrived, including gateway errors. The server shows
received frames, disk usage, quota, blocks, hits, misses and evictions.
LIVE refers to the local snapshot. The view reads memory once per second
without network probes or stats requests. Press `r` to refresh immediately.
The display adjusts to terminal size on refresh.

With both stdin and stdout on a foreground terminal, `-tui` is on by
default. Explicit `-tui` requires a terminal. Background jobs and redirected
or non-terminal runs default to logs. For services and containers with an
allocated terminal, disable the interface explicitly.

    ./ctxwire -mode client -tui=false
    ./ctxwire -mode server -target http://127.0.0.1:9000 -cache "$HOME/.ctxwire" -tui=false

In the built-in view, **q or Ctrl+C shuts down the running proxy**.
SIGTERM also requests shutdown in either mode. The proxy stops accepting
connections and allows up to ten seconds for active requests to finish
before closing remaining connections.

### Optional separate observer

Run the same binary in a separate terminal with the same token setting (unset by default).
On A, keep the SSH forward above running and optionally include the local
client alongside B's server.

    ./ctxwire -mode tui -target http://127.0.0.1:8788 -client-stats http://127.0.0.1:8787

On B, inspect just the server. The same command works on A via SSH.

    ./ctxwire -mode tui

Use an ANSI terminal at least 80 columns wide and 24 lines tall. Press
`r` to refresh or `q` / Ctrl+C to exit without stopping either proxy.
Each panel polls independently every second with a two-second timeout.
Failures (including HTTP 401 for a wrong token and 503 for a busy cache)
or three seconds without a successful update mark old data STALE. The
dashboard retries automatically. Redirecting output or using non-terminal
input prints one snapshot and exits nonzero if any panel is unavailable.

Both proxies serve `GET /_ctxwire/stats`. With a configured token, send
exactly one matching Ctxwire-Token header. Otherwise omit it entirely.
The dashboard accepts numeric loopback HTTP origins only. Never expose
these endpoints publicly. Statistics contain process-wide metadata
across all credential scopes. Polls bypass model
dispatch, cache lookups and request slots. Each process retains at most
32 completed rows in memory. No query, request header or body is recorded.

* Uptime and counters start at process launch. Disk usage counts indexed
  chunk payload bytes against quota, excluding filesystem overhead. Blocks
  are indexed chunks. Hits and misses count reference lookups. Full frames
  do not perform lookups. Evictions count removals by quota, age or entry cap.
* Active counts occupied slots, including streams. Completed counts admitted
  requests after their handler exits. Rows show local start time, path,
  HTTP status selected, milliseconds to response headers and to handler
  end (including streaming or cancellation). These times start at admission.
  Header latency is not time to the first generated token.
* Raw counts complete client bodies or verified server bodies. Framed counts
  encoded request bytes prepared on A or complete frames received on B.
  Client retry rows combine both frames. B records each attempt separately,
  with zero raw bytes for a rejected frame. A failed transfer may appear
  only on A. Modes are full Zstd, delta, retry or `-` if unknown.
* Savings equal 1 − framed / raw across completed rows since startup,
  including rows older than the display history. A dash means no raw bytes.
  These are payload metrics only. They exclude response bytes, dashboard
  traffic, headers, transport overhead and network retransmissions.

## Limits and privacy

* One peer per process pair. Namespace includes token, target, Authorization,
  X-Api-Key, Cookie, OpenAI organization and project. Use separate instances,
  tokens and directories for different trust domains or custom auth schemes.
  A peer can probe reuse within its scope. Sizes and timing can leak patterns.
* Chunks contain sensitive data. No built-in at-rest encryption or secure
  deletion. Avoid backups and shared disks. Stop B and delete its dedicated
  cache to purge it. Idle expiry is 24 hours with minute sweeps while running
  and startup cleanup. LRU bounds payload bytes and 65,536 entries, excluding
  filesystem overhead and a temporary chunk. Monitor disk space and permissions.
* 16 MiB per request, four active requests including streams per process,
  five minutes to read the request or wait for response headers. Excess load
  returns 503. Both sides buffer current requests. A may hold raw, compressed
  and manifest buffers concurrently. Allow several hundred MiB for large
  concurrent requests. Prior bodies are never retained in a session dictionary.
  Compression and disk work may outweigh savings on short or cold requests.
* No payload logging. Treat dashboard metadata as private. Disable sensitive logging at the
  gateway and intermediaries too. Agent or gateway retries are outside ctxwire.

## Reproduce

    go test ./...
    go vet ./...
    go build -o ctxwire .
    python3 tests/terminal.py ./ctxwire
    go test -race ./...
    go test -run '^TestTraffic$' -count=1 -v

Observed Linux amd64, Go 1.26.2, deterministic synthetic JSON with hex
digests. A and B below denote interleaved histories sharing one identity.
Raw counts original body bytes. Zstd counts compressed bytes alone.
Selected counts the smaller framed representation including the 37-byte
prefix. No HTTP, SSH, frp, TCP, response or retry overhead is counted.
The test simulates successful acknowledgments without eviction.

| History | Raw | Zstd | Selected |
|---|---:|---:|---:|
| A cold |4194316|2336799|2336836|
| B cold |4194316|2336666|2336703|
| A edited |4194300|2273713|35256|
| B appended |4194317|2336667|26355|
| A original branch |4194316|2336799|6423|

Compute savings as 1 − selected / baseline. The edited case saves 98.45%
against Zstd. These are synthetic payload measurements. For actual link
savings compare isolated tunnel byte counters before and after equivalent
requests, separating upload from streamed download.

See [protocol](PROTOCOL.md) for integrity and failure semantics.
