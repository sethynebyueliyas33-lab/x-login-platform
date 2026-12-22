# reader

Reads a public X post with no login session at all.

Reads are the bulk of traffic, and every read through the logged-in
session spends account risk (rate limits, 226/344 flags) and dies with
the egress. Public mirror APIs serve the same post with no cookies, so
the login session stays reserved for what only it can do: posting,
replies, analytics.

## Usage

```sh
go run . <post-url-or-id>
# or: go build -o reader . && ./reader <post-url-or-id>
```

The argument may be a full post URL or a bare numeric id (10–25
digits). Output is one JSON object on stdout:

```json
{
  "id": "1234567890123456789",
  "author": "screen_name",
  "text": "post text",
  "likes": 0,
  "views": 0,
  "source": "fxtwitter"
}
```

`likes`/`views` are omitted when the serving source does not provide
them; `source` names the mirror that answered.

## Fallback chain

First success wins, 15 s HTTP timeout per attempt, response bodies
capped at 4 MiB:

1. FxTwitter — `api.fxtwitter.com/status/<id>`
2. VxTwitter — `api.vxtwitter.com/Twitter/status/<id>`
3. oEmbed — `publish.twitter.com/oembed` (text only, last resort;
   HTML stripped, author is the display name)

No credentials are read, sent, or stored.

## Exit codes

| Code | Meaning |
| ---: | --- |
| 0 | Post read; JSON on stdout |
| 1 | Every no-login source failed (each failure on stderr); caller should fall back to the login route |
| 2 | Usage error: wrong argument count or no post id in the argument |
