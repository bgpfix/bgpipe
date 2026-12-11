## Installation

`bgpipe` is a single static binary with no external dependencies. Pick the installation method that fits your workflow:

=== "Docker"

    ```bash
    docker pull ghcr.io/bgpfix/bgpipe:latest
    docker run --rm ghcr.io/bgpfix/bgpipe:latest --help
    ```

    See the [Docker guide](docker.md) for volume mounts, compose examples, and multi-arch support.

=== "Homebrew"

    ```bash
    brew install bgpfix/tap/bgpipe
    ```

=== "Binary"

    ```bash
    wget -O bgpipe \
        https://github.com/bgpfix/bgpipe/releases/latest/download/bgpipe-linux-amd64
    chmod +x bgpipe
    ./bgpipe --help
    ```

    Grab a pre-built binary for your platform from the [GitHub Releases page](https://github.com/bgpfix/bgpipe/releases/latest).

=== "Go install"

    ```bash
    go install github.com/bgpfix/bgpipe@latest
    bgpipe --help
    ```

    Install [Go](https://go.dev/) first. Follow the [go install](https://go.dev/ref/mod#go-install) documentation if needed.

=== "Codespaces"

    Try `bgpipe` in your browser with zero local setup (`bgpipe` and `jq` come pre-installed):

    [![Open in GitHub Codespaces](https://github.com/codespaces/badge.svg)](https://codespaces.new/bgpfix/bgpipe?quickstart=1)

## Running bgpipe

When you run `bgpipe` without any arguments, it will print the help message, for example:

```
Usage: bgpipe [OPTIONS] [--] STAGE1 [OPTIONS] [ARGUMENTS] [--] STAGE2...

Options:
  -v, --version[=true|false]         print detailed version info and quit
  -n, --explain[=true|false]         print the pipeline as configured and quit
  -f, --config string                read options and stages from given file (in place of -f)
  -l, --log string                   log level (debug/info/warn/error/disabled) (default "info")
      --http string                  bind HTTP API + Prometheus /metrics to given address
      --http-auth string             HTTP Basic Auth: user:pass, $ENV_VAR, or a file path
      --http-open[=true|false]       disable HTTP authentication (dangerous)
      --pprof string                 enable pprof: 'http' to add to --http, or addr for separate server
  -e, --events strings               log given events ("all" means all events) (default [PARSE,NOTIFY,ESTABLISHED,EOR])
  -k, --kill strings                 kill session on any of these events
  -i, --stdin[=true|false]           read JSON from stdin
  -o, --stdout[=true|false]          write JSON to stdout
  -I, --stdin-wait[=true|false]      like --stdin but wait for EVENT_ESTABLISHED
  -O, --stdout-wait[=true|false]     like --stdout but wait for EVENT_EOR
      --as4 string                   4-byte ASNs if not known from session or data: auto (4-byte, fall back to 2-byte), on, off (default "auto")
      --addpath string               ADD-PATH if not known from session or data: auto (detect in NLRI), off (default "auto")
      --caps string                  use given BGP capabilities (JSON format)
      --rpki string                  RPKI cache source: URL, RTR host:port, tls://host:port, or a local file path (JSON, CSV, CCR, or an RPKIviews .tgz) (default "https://rpki.cloudflare.com/rpki.json")
      --rpki-refresh duration        RPKI RTR/URL refresh interval (default 1h0m0s)
      --rpki-retry duration          RPKI RTR reconnect interval (default 10m0s)
      --rpki-insecure[=true|false]   do not validate the RPKI RTR server TLS certificate

Supported stages (run <stage> -h to get its help)
  aspa                   validate AS paths using RPKI ASPA
  bgpkit                 stream RIPE RIS and RouteViews archives for a time range, via BGPKIT
  bgpstream              stream RIPE RIS and RouteViews archives for a time range, via BGPStream
  bmp                    collect or export a BMP feed (RFC 7854) over TCP
  combine                merge announcements with the same attributes into one UPDATE
  connect                connect to a BGP endpoint over TCP
  drop                   drop messages that match a filter
  exec                   handle messages in a background process
  grep                   drop messages that DO NOT match a filter
  head                   stop pipeline after N messages
  limit                  limit prefix lengths and counts
  listen                 let a BGP client connect over TCP
  metrics                count messages matching filters (Prometheus metrics)
  mrai                   send prefix announcements at most once per time window (MRAI)
  pipe                   process messages through a named pipe
  read                   read messages from file(s), URL(s), or stdin (-)
  ris-live               read BGP updates from RIPE RIS Live
  rov                    validate route origins using RPKI ROV
  rv-live                read BGP updates from RouteViews.org via Kafka
  speaker                run a simple BGP speaker
  stdin                  read messages from stdin
  stdout                 print messages to stdout
  tag                    add or drop message tags
  update                 modify UPDATE messages
  websocket              process messages over websocket
  write                  write messages to file
```

From the above output, you can learn the basic syntax of a *pipeline*, which is a sequence of *stages*. Usually the stages are separated by `--` characters; otherwise, `bgpipe` will try to separate the stages automatically, although this can lead to ambiguities for more complex pipelines. Global `bgpipe` options are specified before the first stage, and options for each stage are specified immediately after the stage name.

The `--events` and `--kill` options, and the `--wait` and `--stop` stage options, take event names: eg. `ESTABLISHED` when the BGP session is up, or `limit/session` when a stage reports a problem. See [Events](events.md) for all of them.

A *stage* is a specific processing step in the pipeline, such as connecting to a BGP endpoint, filtering messages, or executing a command. You can think of it as a building block that performs a specific task in the overall message processing flow. For a catalog of stages and their options, see the [Stages overview](stages/index.md) and the per-stage docs. In order to learn more about a specific stage, you can run `bgpipe <stage> -h`, for example:

```
$ bgpipe connect -h
Stage usage: connect [OPTIONS] ADDR

Description: connect to a BGP endpoint over TCP

Options:
      --bind string                local address to bind to (IP or IP:port)
      --md5 string                 TCP MD5 password ($ENV_VAR, /file path, or literal)
      --transparent[=true|false]   transparent proxy mode (Linux TPROXY; spoof source, derive endpoints from the listen side)
      --ttl int                    outgoing IP TTL / hop limit (0 means default)
      --timeout duration           TCP connect timeout (0 means off) (default 15s)
      --closed-timeout duration    TCP half-closed timeout (0 means off) (default 1s)
      --keepalive duration         TCP keepalive period (-1 means off) (default 15s)
      --retry[=true|false]         retry on connection errors
      --retry-max int              maximum number of connection retries (0 means unlimited)
      --tls[=true|false]           connect over TLS
      --insecure[=true|false]      do not validate TLS certificates
      --no-ipv6[=true|false]       avoid IPv6 if possible

Common Options:
  -L, --left[=true|false]          read messages flowing left
  -R, --right[=true|false]         read messages flowing right
  -A, --args[=true|false]          consume all CLI arguments till --
  -W, --wait strings               wait for given event before starting
  -S, --stop strings               stop after given event is handled
  -N, --new string                 which stage to send new messages to (default "next")
  -O, --of stringArray             stage output filter (drop non-matching output)
      --rate-limit float           delay messages if over the rate limit
      --rate-sample float          sample messages if over the rate limit
```

As you can see, the `connect` stage has its own set of options, such as `--timeout`, `--closed-timeout`, and `--md5`, which are specific to establishing a BGP connection. The common options, such as `-L`, `-R`, etc. are available for all stages and control how the stage operates in the pipeline context.

Messages flow through the pipeline in two directions: *right*, from the first stage towards the last, and *left*, the other way. A stage reads the messages flowing right, and writes new messages to the right. The ends of the pipeline, usually a BGP peer, a file, or a live stream, are the exceptions: the first stage reads the messages flowing left, and the last stage writes to the left. For example, in `bgpipe -- listen :179 -- connect 192.0.2.1`, the messages from the `listen` peer flow right, to `connect`, and the messages from the `connect` peer flow left, to `listen`. Use `-L`, `-R`, or `-LR` (both) to choose what a stage reads; see [Direction](stages/index.md#direction) for details.

For writing BGP message filters used by the `grep` and `drop` stages, see the dedicated [filter reference](filters.md) with attributes, operators, and examples.

### Config files

Long pipelines are easier to read, diff, and keep secrets out of, in a file:
`bgpipe -f pipeline.conf`. The file uses the same syntax as the command line,
and its contents replace `-f FILE` in place, so you can still add options
before and stages after it. On top of shell-like quoting:

- `#` starts a comment, and empty lines are ignored,
- a line that starts with a word (not indented, not an option) starts a new stage,
- indented lines continue the current stage, eg. to group its options,
- `\` at the end of a line continues it, and `--` works as on the command line,
  so CLI examples (even with the leading `bgpipe`) can be pasted as-is.

As on the command line, global options go before the first stage, and stage
options go before stage arguments.

```bash
# /etc/bgpipe/edge.conf
--rpki tls://rtr.example.net:8283
--http 127.0.0.1:8080 --http-open

listen --peer 192.0.2.1 --md5 /etc/bgpipe/md5.secret :179
rov --invalid withdraw
aspa --role customer
update --del-com '65000:*'
       --strip-private
connect --md5 /etc/bgpipe/md5.secret 10.0.0.1
```

### Exit codes

| Code | Meaning |
|------|---------|
| `0` | Success: input fully processed, or stopped by a signal (SIGINT/SIGTERM) |
| `1` | Runtime error, eg. connection refused or closed by the peer, or an input file that could not be opened |
| `2` | Configuration error: invalid options or stages, or an RPKI / HTTP setup that failed at startup |
| `3` | Session killed by a `--kill` event |

Supervisors like systemd can use these to decide whether a restart makes sense (eg. `RestartPreventExitStatus=2`).

Logs go to stderr, with ANSI colors only when it is a terminal (the same for `--explain` on stdout); set [`NO_COLOR=1`](https://no-color.org/) to disable colors entirely.

## Reading MRT files

Let's demonstrate basic message processing by reading MRT files. MRT files are a standard format for storing BGP messages, and `bgpipe` can read them from a file or a URL. You can even stream MRT files directly from the [RIPE NCC RIS](https://ris.ripe.net/docs/mrt/) or [RouteViews](https://archive.routeviews.org/) archives.

Below is an example of reading a compressed MRT file from the RIPE NCC RIS archive, filtering it for a specific prefix, and printing the results to stdout (see [read](stages/read.md), [grep](stages/grep.md), and [stdout](stages/stdout.md)):

```json
$ bgpipe \
    -- read https://data.ris.ripe.net/rrc01/latest-update.gz \
    -- grep 'prefix ~ 8.0.0.0/8' \
    -- stdout
2025-07-04 13:17:47 INF streaming https://data.ris.ripe.net/rrc01/latest-update.gz stage="[1] read"
["R",6826,"2025-07-04T13:05:19.000","UPDATE",{"reach":["8.20.247.0/24","8.26.56.0/24","104.37.179.0/24","199.167.65.0/24"],"attrs":{"ORIGIN":{"flags":"T","value":"IGP"},"ASPATH":{"flags":"T","value":[8218,174,20473,23393]},"NEXTHOP":{"flags":"T","value":"5.57.80.210"},"MED":{"flags":"O","value":4},"COMMUNITY":{"flags":"OT","value":["8218:102","8218:20000","8218:20110"]}}},{"PEER_AS":"8218","PEER_IP":"5.57.80.210","LOCAL_AS":"12654","LOCAL_IP":"5.57.80.4"}]
["R",7431,"2025-07-04T13:05:21.000","UPDATE",{"reach":["8.20.247.0/24","8.26.56.0/24","104.37.179.0/24","199.167.65.0/24"],"attrs":{"ORIGIN":{"flags":"T","value":"IGP"},"ASPATH":{"flags":"T","value":[8218,20473,23393]},"NEXTHOP":{"flags":"T","value":"5.57.80.210"},"MED":{"flags":"O","value":4},"COMMUNITY":{"flags":"OT","value":["8218:102","8218:20000","8218:20110"]},"OTC":{"flags":"OTP","value":"0x00001a79"}}},{"LOCAL_AS":"12654","LOCAL_IP":"5.57.80.4","PEER_AS":"8218","PEER_IP":"5.57.80.210"}]
// ...
```

In the above, the `read` stage streams the latest BGP updates from the `rrc01` RIPE RIS collector, uncompresses the data on the fly, and sends back to the pipeline for further processing. Next, the `grep` stage captures these messages, applies [a BGP message filter](filters.md) that an IP prefix must overlap with `8.0.0.0/8`, and sends matching messages to the next stage (non-matching traffic is dropped). Finally, the `stdout` stage converts the messages to [JSON format](json-format.md) and prints them to the standard output.

Note that `bgpipe` provides the `--explain` (short `-n`) debugging option that prints the pipeline as configured, but without actually running anything. For example:

```json
$ bgpipe -n \
    -- read https://data.ris.ripe.net/rrc01/latest-update.gz \
    -- grep 'prefix ~ 8.0.0.0/8' \
    -- stdout
--> MESSAGES FLOWING RIGHT -->
  [1] read https://data.ris.ripe.net/rrc01/latest-update.gz
      writes messages to pipeline inputs=1
  [2] grep prefix ~ 8.0.0.0/8
      reads messages from pipeline callbacks=1 types=[ALL] parse=1
  [3] stdout
      reads messages from pipeline callbacks=1 types=[ALL] parse=1

<-- MESSAGES FLOWING LEFT <--
  (none)
```

Each stage shows whether it reads and/or writes messages, which message `types`
its callbacks see, how many callbacks need to `parse` messages (which costs CPU,
and depends on the BGP capabilities negotiated at runtime, eg. ADD-PATH, so
`--explain` cannot show them), and whether it only mirrors messages (`copy`).

Last but not least, instead of putting the `stdout` stage explicitly in the pipeline, you can use the `--stdout` (short `-o`) option to `bgpipe`, in order to print BGP messages to stdout automatically. It will print all messages that make it to the very end of the left-hand side *or* right-hand side of the pipeline, ie. all messages that are not dropped by any stage.

```json
$ bgpipe -o \
    -- read https://data.ris.ripe.net/rrc01/latest-update.gz \
    -- grep 'prefix ~ 8.0.0.0/8'
...
```

## Reading RIB snapshots

Collectors publish two kinds of MRT files: the *update dumps* used above, and *table dumps* -- full snapshots of every route each peer had at a given moment. `bgpipe` reads both. A table dump has no BGP messages in it, so each RIB entry is converted into a synthetic UPDATE tagged with the peer it came from:

```json
$ bgpipe -o -- read https://data.ris.ripe.net/rrc01/latest-bview.gz
["L",106,"2026-07-24T16:00:00.000","UPDATE",{"reach":["21.0.0.0/8","22.0.0.0/8","26.0.0.0/8","28.0.0.0/8","29.0.0.0/8","30.0.0.0/8","33.0.0.0/8"],"attrs":{"ORIGIN":{"flags":"T","value":"IGP"},"ASPATH":{"flags":"T","value":[917,60068,3356,749]},"NEXTHOP":{"flags":"T","value":"5.57.81.231"},"COMMUNITY":{"flags":"OT","value":["917:56020","3356:3","3356:22","3356:70","3356:123","3356:575","3356:2013","3356:9999","57695:13000","60068:203","60068:2000","60068:2340","60068:7040"]}}},{"PEER_AS":"917","PEER_IP":"5.57.81.231"}]
// ...
```

Note how the seven prefixes above share one UPDATE: they were adjacent in the snapshot and had identical attributes, so `bgpipe` bundled them just like a real router would.

Since a snapshot holds every peer's table at once, you will usually want to narrow it down -- for instance to a single peer, using a [tag filter](filters.md#tags):

```bash
bgpipe -o -- read https://data.ris.ripe.net/rrc01/latest-bview.gz \
    -- grep 'tag[PEER_AS] == "8218"'
```

See [MRT files](mrt.md) for the full picture, including RPKI-validating an entire routing table.

## Connecting to a BGP speaker

Now that you know how to read MRT files, let's connect to a BGP speaker and process messages in real-time. You can use the [connect](stages/connect.md) stage to establish the TCP connection, and the [speaker](stages/speaker.md) stage to open and maintain a BGP session.

We will use this opportunity to connect to one of [the BGP projects run by Łukasz Bromirski](https://lukasz.bromirski.net/projects/). The following command connects to the [BGP Blackholing with Flowspec endpoint](https://lukasz.bromirski.net/bgp-fs-blackholing/) and prints the conversation to stdout, which demonstrates that `bgpipe` supports [Flowspec](https://datatracker.ietf.org/doc/html/rfc8955):

```json
$ bgpipe -o \
    -- speaker --active --asn 65055 \
    -- connect 85.232.240.180
2025-07-11 10:47:20 INF dialing 85.232.240.180:179 stage="[2] connect"
2025-07-11 10:47:20 INF connection R_LOCAL = 192.168.200.202:59438 stage="[2] connect"
2025-07-11 10:47:20 INF connection R_REMOTE = 85.232.240.180:179 stage="[2] connect"
2025-07-11 10:47:20 INF connected 192.168.200.202:59438 -> 85.232.240.180:179 stage="[2] connect"
["R",1,"2025-07-11T08:47:20.650","OPEN",{"bgp":4,"asn":65055,"id":"0.0.0.1","hold":90,"caps":{"MP":["IPV4/UNICAST","IPV4/FLOWSPEC","IPV6/UNICAST","IPV6/FLOWSPEC"],"ROUTE_REFRESH":true,"EXTENDED_MESSAGE":true,"AS4":65055}},{}]
["L",1,"2025-07-11T08:47:22.659","OPEN",{"bgp":4,"asn":65055,"id":"85.232.240.180","hold":7200,"caps":{"MP":["IPV4/FLOWSPEC"],"ROUTE_REFRESH":true,"EXTENDED_NEXTHOP":["IPV4/UNICAST/IPV6","IPV4/MULTICAST/IPV6","IPV4/MPLS_VPN/IPV6"],"AS4":65055,"PRE_ROUTE_REFRESH":true}},{}]
["L",2,"2025-07-11T08:47:22.659","KEEPALIVE",null,{}]
["R",2,"2025-07-11T08:47:22.659","KEEPALIVE",null,{}]
2025-07-11 10:47:22 INF negotiated session capabilities caps="{\"MP\":[\"IPV4/FLOWSPEC\"],\"ROUTE_REFRESH\":true,\"AS4\":65055}"
2025-07-11 10:47:22 INF event bgpfix/pipe.ESTABLISHED evseq=15 vals=[1752223642]
...
```

## Proxying BGP sessions

Let's now see how to use `bgpipe` to proxy BGP sessions. You can use the [listen](stages/listen.md) stage to accept incoming connections on one side, and the [connect](stages/connect.md) stage to forward BGP messages to another router on another side. This allows you to create a transparent proxy that can filter, modify, or log BGP messages.

For example, let's use the [Vultr's BGP feature](https://docs.vultr.com/configuring-bgp-on-vultr), where you already have a local BIRD instance, with the following configuration:

```sh
log syslog all;
router id 1.2.3.4;

protocol bgp vultr
{
  local as 123;
  source address 1.2.3.4;
  ipv4 {
    import none;
    export none;
  };
  graceful restart on;
  multihop 2;
  neighbor 169.254.169.254 as 64515;
  password "solarwinds123";
}
```

Let's say you'd like to see all UPDATEs that match a specific ASN `15169`. First, let's run a `bgpipe` proxy that listens on port `1790` and connects to the upstream router with TCP-MD5 when its client connects.

```json
$ bgpipe \
  -- connect --wait listen --md5 "solarwinds123" 169.254.169.254 \
  -- stdout -LR --if "as_path = 15169" \
  -- listen localhost:1790
2025-07-11 09:16:47 INF listening on 127.0.0.1:1790 stage="[3] listen"
```

Now let's reconfigure the BIRD instance to connect to `bgpipe` instead of the upstream router. Change the `neighbor` line in the BIRD configuration to point to `localhost:1790`:

```sh
// ...
protocol bgp vultr
{
  // ...
  neighbor 127.0.0.1 port 1790 as 64515;
  // password ""; // no password needed
}
```

Finally, restart your BIRD instance and you should see `bgpipe` reporting new connections, followed by JSON representations of BGP messages matching your filter:

```json
2025-07-11 11:23:45 INF connection R_LOCAL = 127.0.0.1:1790 stage="[3] listen"
2025-07-11 11:23:45 INF connection R_REMOTE = 1.2.3.4:36297 stage="[3] listen"
2025-07-11 11:23:45 INF connected 127.0.0.1:1790 -> 1.2.3.4:36297 stage="[3] listen"
2025-07-11 11:23:45 INF dialing 169.254.169.254:179 stage="[1] connect"
2025-07-11 11:23:45 INF connection L_LOCAL = 1.2.3.4:33514 stage="[1] connect"
2025-07-11 11:23:45 INF connection L_REMOTE = 169.254.169.254:179 stage="[1] connect"
2025-07-11 11:23:45 INF connected 1.2.3.4:33514 -> 169.254.169.254:179 stage="[1] connect"
2025-07-11 11:23:46 INF negotiated session capabilities caps="{\"MP\":[\"IPV4/UNICAST\"],\"ROUTE_REFRESH\":true,\"GRACEFUL_RESTART\":true,\"AS4\":64515,\"ENHANCED_ROUTE_REFRESH\":true,\"LLGR\":true}"
2025-07-11 11:23:46 INF event bgpfix/pipe.ESTABLISHED evseq=15 vals=[1752233026]
2025-07-11 11:23:49 INF event bgpfix/pipe.EOR evdir=L evseq=18
["R",243,"2025-07-11T11:23:50.860","UPDATE",{"reach":[...],"attrs":{"ORIGIN":{"flags":"T","value":"EGP"},"ASPATH":{"flags":"TX","value":[64515,65534,20473,15169,396982]},"NEXTHOP":{"flags":"T","value":"169.254.169.254"},"COMMUNITY":{"flags":"OT","value":["20473:300","20473:15169","64515:44"]},"LARGE_COMMUNITY":{"flags":"OT","value":["20473:300:15169"]}}},{}]
...
```

## Filtering with Python scripts

The [exec](stages/exec.md) stage lets you process BGP messages with external scripts. `bgpipe` sends JSON arrays (see [JSON format docs](json-format.md)) to the script's stdin and reads modified/filtered messages from stdout. This makes it easy to implement custom BGP logic in any language.

Here's a simple Python script that only allows IPv4 prefixes shorter than `/16`:

```python
#!/usr/bin/env python3

import sys
import json

for line in sys.stdin:
    msg = json.loads(line)
    if msg[3] == "UPDATE":
        if "reach" in msg[4]: 
            msg[4]["reach"] = [p for p in msg[4]["reach"] if int(p.split("/")[1]) < 16]
            if len(msg[4]["reach"]) > 0 :
                print(json.dumps(msg), flush=True)
```

Use it in a pipeline, stop after printing the first 10 messages:

```sh
chmod +x ./drop-long-prefixes.py
bgpipe -o \
  -- read https://data.ris.ripe.net/rrc01/latest-update.gz \
  -- exec ./drop-long-prefixes.py \
| head
```

The script receives each message as a JSON array `[dir, seq, time, type, data, meta]`, processes it, and forwards it downstream. You can modify messages, drop them (by not printing), or generate new ones. For bidirectional processing, remember to use the `-LR` flags on the `exec` stage.

## Conclusion

For more practical pipelines and advanced use cases, check out the [examples](examples.md) page. It contains real-world bgpipe command lines for BGP monitoring, proxying, filtering, and more.

Happy bgpiping!
