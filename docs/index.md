---
description: "bgpipe is an open-source BGP reverse proxy and pipeline processor - filter, transform, and monitor live BGP sessions and historical RIPE RIS / RouteViews archives (BGPStream & BGPKIT compatible) with RPKI validation, JSON translation, and composable stages."
---

# bgpipe: BGP pipeline processor

**bgpipe** is an open-source tool that processes [BGP](https://en.wikipedia.org/wiki/Border_Gateway_Protocol) messages
through a pipeline of composable stages - [*bridging the gaps*](https://www.youtube.com/watch?v=Y-YCYXGF_UY) between monitoring and control.

Usually, bgpipe sits between routers as a transparent proxy, auditing, filtering, and transforming BGP sessions on the fly.
The same pipeline works on BMP feeds from your routers, live streams from RIPE RIS and RouteViews, and **25+ years of historical BGP archives** (1999-present) with built-in [BGPStream](stages/bgpstream.md) and [BGPKIT](stages/bgpkit.md) broker compatibility - stream straight from the archives with no local downloads.
Built on the [bgpfix](https://bgpfix.org/) library, written in [Go](https://go.dev/), and distributed under the MIT license.
Started in 2023 as part of a [research project](https://dl.acm.org/doi/10.1145/3634737.3657000) at the [Polish Academy of Sciences](https://www.iitis.pl/en).

<div class="bgpipe-flow">
  <div class="flow-col">
    <span class="flow-title">sources</span>
    <a href="stages/listen/">listen</a>
    <a href="stages/connect/">connect</a>
    <a href="stages/read/">read</a>
    <a href="stages/stdin/">stdin</a>
    <a href="stages/ris-live/">ris-live</a>
    <a href="stages/rv-live/">rv-live</a>
    <a href="stages/bgpstream/">bgpstream</a>
    <a href="stages/bgpkit/">bgpkit</a>
    <a href="stages/bmp/">bmp</a>
  </div>
  <div class="flow-arrow"></div>
  <div class="flow-col flow-wide">
    <span class="flow-title">processors</span>
    <a href="stages/grep/">grep</a>
    <a href="stages/grep/">drop</a>
    <a href="stages/rov/">rov</a>
    <a href="stages/aspa/">aspa</a>
    <a href="stages/limit/">limit</a>
    <a href="stages/combine/">combine</a>
    <a href="stages/mrai/">mrai</a>
    <a href="stages/update/">update</a>
    <a href="stages/tag/">tag</a>
    <a href="stages/head/">head</a>
    <a href="stages/metrics/">metrics</a>
    <a href="stages/exec/">exec</a>
    <a href="stages/pipe/">pipe</a>
    <a href="stages/websocket/">websocket</a>
  </div>
  <div class="flow-arrow"></div>
  <div class="flow-col">
    <span class="flow-title">sinks</span>
    <a href="stages/connect/">connect</a>
    <a href="stages/listen/">listen</a>
    <a href="stages/write/">write</a>
    <a href="stages/stdout/">stdout</a>
    <a href="stages/websocket/">websocket</a>
    <a href="stages/bmp/">bmp</a>
  </div>
</div>

Each stage does one thing; chain them with `--`. Messages flow in both directions,
so the very same pipeline can sit inside a live BGP session.

<div class="grid cards" markdown>

-   :material-rocket-launch:{ .lg } __Quick Start__

    Get started in minutes<br>
    [:octicons-arrow-right-24: Quick Start](quickstart.md)

-   :material-list-box:{ .lg } __Examples__

    See bgpipe in action<br>
    [:octicons-arrow-right-24: Examples](examples.md)

-   :simple-github:{ .lg } __Downloads__

    Download and install bgpipe<br>
    [:octicons-arrow-right-24: GitHub Releases](https://github.com/bgpfix/bgpipe/releases)

-   :material-pipe:{ .lg } __Stages__

    Browse the building blocks<br>
    [:octicons-arrow-right-24: Stage Reference](stages/index.md)

</div>

## Quick Demo

Stream [live from RIPE RIS](https://ris-live.ripe.net/), add [RPKI validation](https://en.wikipedia.org/wiki/Resource_Public_Key_Infrastructure) on the fly, and show RPKI-invalid announcements:

```bash
$ docker run --rm ghcr.io/bgpfix/bgpipe:latest -o \
    -- ris-live \
    -- rov --invalid=keep \
    -- grep 'tag[rov/status] == INVALID'
```

Sample output:
```json
[
    "R",
    10843,
    "2026-02-10T12:47:02.900",
    "UPDATE",
    {
        "reach":["201.49.180.0/23","201.49.181.0/24"],
        "attrs":{
            "ORIGIN":{"flags":"T","value":"IGP"},
            "ASPATH":{"flags":"T","value":[199524,174,52320,53062,262907,262907,262907,262907,262907,52900,273801]},
            "NEXTHOP":{"flags":"T","value":"196.60.9.188"}
        }
    },
    {
        "COLLECTOR":"rrc19",
        "PEER_AS":"199524",
        "PEER_IP":"196.60.9.188",
        "ris-live/host":"rrc19.ripe.net",
        "ris-live/id":"196.60.9.188-019c479748f40019",
        "rov/201.49.180.0/23":"INVALID",
        "rov/201.49.181.0/24":"INVALID",
        "rov/status":"INVALID"
    }
]
```

More one-liners:

```bash
# historical BGP: stream the last hour from RIPE RIS & RouteViews (BGPStream / BGPKIT compatible)
$ bgpipe -o -- bgpstream -c rrc00,linx -d 1h -- grep 'prefix <= 1.1.1.0/24'

# grab a peer's full RIB snapshot at 08:00 + 2h of updates into a compressed MRT file (or use bgpkit)
$ bgpipe -- bgpstream -c rrc00 -D rib-updates -t '2026-11-20 08:00' -d 2h \
    -- grep 'tag[PEER_AS] == 6939' -- write he.mrt.gz

# proxy a BGP session, dump messages to stdout, withdraw RPKI-invalid prefixes
$ bgpipe -o -- listen --peer 198.51.100.7 :179 -- rov -- connect --wait listen 192.0.2.1

# BMP station: collect from your routers, keep post-policy routes, archive as MRT
$ bgpipe -- bmp --listen --peer 192.0.2.0/24 :11019 \
    -- grep 'tag[bmp/rib] == in-post' -- write --every 15m 'bmp.$TIME.mrt.gz'

# turn RIPE RIS Live into a BMP feed for your own collector
$ bgpipe -- ris-live -- bmp --write collector.example.net:11019
```

## Install

=== "Docker"

    ```bash
    docker pull ghcr.io/bgpfix/bgpipe:latest
    ```

=== "Homebrew"

    ```bash
    brew install bgpfix/tap/bgpipe
    ```

=== "Binary"

    ```bash
    wget -O bgpipe \
        https://github.com/bgpfix/bgpipe/releases/latest/download/bgpipe-linux-amd64
    chmod +x bgpipe
    ```

=== "Go install"

    ```bash
    go install github.com/bgpfix/bgpipe@latest
    ```

=== "Codespaces"

    Try `bgpipe` in your browser with zero local setup:

    [![Open in GitHub Codespaces](https://github.com/codespaces/badge.svg)](https://codespaces.new/bgpfix/bgpipe?quickstart=1)

A single static binary, no dependencies - see the [Quick Start](quickstart.md) for details and other platforms.

## Use Cases

<div class="grid cards" markdown>

-   :material-shield-lock:{ .lg } **BGP Firewall**

    Drop-in proxy with RPKI ROV + ASPA validation, prefix limits, and rate limiting

-   :material-code-json:{ .lg } **Full JSON Translation**

    Bidirectional BGP <-> JSON including Flowspec - pipe through jq, Python, anything

-   :material-database:{ .lg } **Historical & MRT Archives**

    Stream 25+ years of RIPE RIS & RouteViews history via [bgpstream](stages/bgpstream.md) and [bgpkit](stages/bgpkit.md) with no local copies, or process MRT updates and RIB dumps at ~1M msg/s

-   :material-console:{ .lg } **Scriptable Pipeline**

    Chain stages, pipe messages through external programs, or run your [ExaBGP scripts](exabgp.md) unchanged

-   :material-earth:{ .lg } **Live BGP Monitoring**

    Stream from RIPE RIS Live or RouteViews with real-time filters

-   :material-radar:{ .lg } **BMP Station & Exporter**

    Collect BMP from your routers, or turn any session, archive, or feed into BMP

-   :material-lock:{ .lg } **Secure Transport**

    Add TCP-MD5 to sessions, proxy over encrypted WebSockets

-   :material-speedometer:{ .lg } **Fast & Hardened**

    ~1M messages/s, zero-allocation parsing, fuzzed parsers, and safe defaults

</div>

## Features

- **Fast** - UPDATE parsing in ~175 ns with zero allocations; ~1M messages/s from MRT to JSON on one box
- **Hardened** - all parsers are fuzzed: malformed input from a peer or a public feed can't crash the process
- **Safe by default** - peer allow-lists, authenticated servers, and slow clients can never stall a session
- **Interop-tested** - every change runs against GoBGP, BIRD, FRR, ExaBGP, NLnet Labs Rotonda, and FastNetMon Netom
- **Transparent proxy** - with [TPROXY mode](stages/connect.md#transparent-mode), invisible even at the IP layer: no router reconfiguration
- **RPKI** - origin validation ([rov](stages/rov.md), RFC 6811) and route leak detection ([aspa](stages/aspa.md), IETF draft-29) - before router vendors ship it
- **Route policy** - prefix and rate [limits](stages/limit.md); AS_PATH, community, MED, LOCAL_PREF and ORIGIN rewrites with [update](stages/update.md)
- **Every format** - [JSON](json-format.md) (incl. [Flowspec](flowspec.md)), [MRT](mrt.md) updates and RIB dumps, BMP, OpenBMP, [ExaBGP](exabgp.md) commands, and raw BGP; gzip/bzip2/zstd; files, URLs, and pipes
- **Historical BGP archives** - built-in [bgpstream](stages/bgpstream.md) and [bgpkit](stages/bgpkit.md) stages (BGPStream & BGPKIT broker compatible): stream update and RIB dumps since 1999 with exact time slicing directly into filters, RPKI, JSON, or live BGP sessions
- **BMP** - a [station and exporter](stages/bmp.md) over TCP or TLS: ADD-PATH per address family, RIB views, Peer Up/Down events, and statistics as metrics
- **Glue** - a concise [filter language](filters.md), message [tags](stages/tag.md), external programs, WebSockets, TCP-MD5, and [config files](quickstart.md#config-files)
- **Observable** - live dashboard, Prometheus metrics, health checks, and pprof over the [HTTP API](http-api.md)
- **26 stages** - composable building blocks, each doing one thing well ([full list](stages/index.md))

## Project

bgpipe is hosted on [GitHub](https://github.com/bgpfix/bgpipe) under the MIT license,
built on the [bgpfix](https://bgpfix.org/) library.

- Watch the [RIPE 88 talk](https://ripe88.ripe.net/archives/video/1365/) for a 15-minute introduction
- Read the [Kirin attack paper](https://kirin-attack.github.io/) that started the project
- Report bugs and request features on [GitHub Issues](https://github.com/bgpfix/bgpipe/issues)
- For collaboration inquiries, contact [bgpipe@bgpipe.org](mailto:bgpipe@bgpipe.org)
