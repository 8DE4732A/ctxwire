# ctxwire

Lossless request compression for two trusted machines. Point the agent at A.
A sends a compressed body or chunk references over a private tunnel to B.
B verifies the reconstructed bytes and POSTs once to a fixed gateway.
HTTP responses including SSE stream back immediately. No JSON rewriting,
prompt trimming, model selection, KV cache or provider token savings.

Supported POST paths are /v1/chat/completions, /v1/responses and /v1/messages.
Query strings and end-to-end headers pass through. Host, framing, hop headers
and reserved Ctxwire-Token and Ctxwire-Result are handled by the proxy.
No trailers, upgrades, WebSockets, redirects followed internally or GET APIs.

## Run

Build on each machine with Go 1.26.2 or compatible newer Go.

    go build -o ctxwire .

Generate a shared random secret once with `openssl rand -hex 32`. Provision
it privately as CTXWIRE_TOKEN on A and B. Keep it separate from model keys.
Both listeners require numeric loopback addresses. Trust all local users on A,
where the agent-facing listener is unauthenticated.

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
Continue supplying the gateway credentials as usual. The gateway origin
must have no path prefix and use HTTPS or numeric loopback HTTP.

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
The token authenticates A and SSH authenticates B and protects both
directions, including URLs, headers, credentials and cache hints.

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
* No payload logging or metrics endpoint. Disable sensitive logging at the
  gateway and intermediaries too. Agent or gateway retries are outside ctxwire.

## Reproduce

    go test ./...
    go vet ./...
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
