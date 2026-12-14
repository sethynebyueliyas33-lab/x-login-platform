# forwarder-go

Go implementation of [`../socks5_forward.py`](../socks5_forward.py): a
loopback no-auth SOCKS5 front that speaks SOCKS5 with
username/password auth to the upstream residential proxy.

## Why Go for this component

Language choice follows the component, not habit. This one is a
long-lived network daemon, which is Go's home turf:

- single static binary — the systemd unit no longer needs a Python
  interpreter or venv on the box;
- a goroutine per connection instead of a thread per connection;
- the SOCKS5 handshake is typed end to end, and `go vet` + unit tests
  cover the wire format.

Python stays where its ecosystem is strongest (browser automation,
transcription, data work). This daemon is not that.

## Equivalence contract

Wire behaviour matches the Python version byte for byte:

| Behaviour | Python | Go |
| --- | --- | --- |
| Greeting | replies `05 00` (no auth) regardless of offered methods | same |
| Non-CONNECT cmd / bad version | `05 07 …` reply, close | same |
| Unknown address type | `05 08 …` reply, close | same |
| Address types | IPv4 / domain (length prefix preserved) / IPv6, forwarded raw upstream | same |
| Upstream auth | offers only method `02`, RFC 1929 user/pass | same |
| Upstream failure (auth or CONNECT) | close client silently, no reply | same |
| Success reply | `05 00 00 01 0.0.0.0:0` | same |
| Relay | two threads, half-close on EOF | two goroutines, half-close on EOF |
| Handshake timeouts | client 60s, upstream connect+handshake 30s | same |
| Env file / overrides | `PROXY_ENV_FILE`, `LISTEN_HOST`, `LISTEN_PORT` | same names |
| Logging | startup line with upstream host label, never credentials | same |

One deliberate difference: after CONNECT succeeds, the Go version
clears handshake deadlines for the relay phase instead of inheriting
the Python socket timeout, so a long-lived idle connection is not
dropped by a handshake timer. That is a fix, not a behaviour change
any client can observe on the wire.

## Build and test

```bash
cd egress/forwarder-go
go vet ./...
go test ./...
go build -o forwarder-go .
```

## Run (parallel soak, not deployed yet)

The Python forwarder stays the deployed one on 1080. Run this on a
spare port against the same env file and compare:

```bash
PROXY_ENV_FILE=../.proxy-env LISTEN_PORT=1082 ./forwarder-go
curl -x socks5h://127.0.0.1:1082 https://example.com -o /dev/null -w '%{http_code}\n'
curl -x socks5h://127.0.0.1:1080 https://example.com -o /dev/null -w '%{http_code}\n'
```

Cutover (pointing the systemd unit at the binary) is a separate,
deliberate step after the soak — not part of this change.
