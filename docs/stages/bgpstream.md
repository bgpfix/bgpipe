# bgpstream

Stream historical BGP data from RIPE RIS and RouteViews, for a given time
range, found with the BGPStream Broker.

## Synopsis

```
bgpipe [...] -- bgpstream [OPTIONS]
```

## Description

The **bgpstream** stage is the [bgpkit](bgpkit.md) stage with another index of
the same archives: it finds the [MRT files](../mrt.md) with the public
[BGPStream Broker](https://bgpstream.caida.org/) run by
[CAIDA](https://www.caida.org/), the index behind
[BGPStream](https://bgpstream.caida.org/docs/tools/bgpreader) and its
`bgpreader` tool. Everything else is the same as in [bgpkit](bgpkit.md): the
options, [updates and RIB dumps](bgpkit.md#updates-and-rib-dumps), the
[time range](bgpkit.md#time-range), the
[collector names and tags](bgpkit.md#collectors-and-tags), and the output, so
the two stages are interchangeable. Only UPDATE messages are passed by
default; use `--type all` for all messages.

Use bgpstream as a fallback when the BGPKIT Broker is unavailable, or to get
the same files as `bgpreader`. Compared with bgpkit:

- **Collectors**: the BGPStream Broker lists fewer RouteViews collectors,
  without the newest ones (eg. `route-views7`, `route-views8`, and IXP
  collectors named like `amsix.ams` or `decix.fra`). See its
  [collector list](https://broker.bgpstream.caida.org/v2/meta/projects).
- **File sizes**: the broker does not report them, so the stage logs only the
  number of files before it starts, and `--dry-run` prints `-` for each size.
- **Data**: only the RIPE RIS and RouteViews MRT archives; CAIDA's BMP streams
  (project `caida-bmp`) are not supported.

The table below translates `bgpreader` options to bgpipe. Unlike `bgpreader`,
bgpipe filters whole BGP messages, not individual prefixes (see
[bgpkit filtering](bgpkit.md#filtering)).

| bgpreader | bgpipe |
|-----------|--------|
| `-w START,END` | `bgpstream -t START -T END` (END excluded) |
| `-I '1 h'` (the last hour) | `bgpstream -d 1h` |
| `-p ris` / `-p routeviews` | `bgpstream -P ris` / `bgpstream -P rv` |
| `-c COLLECTOR` | `bgpstream -c COLLECTOR` |
| `-t ribs` / `-t updates` | `bgpstream -D rib` / `bgpstream -D updates` |
| `-l` (live) | [ris-live](ris-live.md), [rv-live](rv-live.md) |
| `-k PREFIX` | `grep 'prefix <= PREFIX'` |
| `-a ASN` | `grep 'as_origin == ASN'` |
| `-j ASN` / `-J ASN` | `grep 'tag[PEER_AS] == ASN'` / `drop 'tag[PEER_AS] == ASN'` |
| `-y A:B` | `grep 'community == "A:B"'` |
| `-A REGEX` | `grep 'aspath ~ "REGEX"'`, with `,` between ASNs (see [AS Path](../filters.md#as-path)) |

## Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `-t`, `--start-ts` | string | | Start of the time range |
| `-T`, `--end-ts` | string | | End of the time range, excluded (default: start + duration, or now) |
| `-d`, `--duration` | string | | Length of the time range, eg. `30m`, `2h`, or `1d` |
| `-c`, `--collector` | strings | *(all)* | Collector(s), eg. `rrc00,linx,route-views2` |
| `-P`, `--project` | string | *(both)* | `ris` (RIPE RIS) or `rv` (RouteViews) |
| `-D`, `--dump-type` | string | `updates` | `updates`, `rib`, or `rib-updates` (both) |
| `--broker` | string | `https://broker.bgpstream.caida.org/v2` | BGPStream Broker API URL (the default public broker is restricted to `*.ris.ripe.net` and `*.routeviews.org` archive URLs; custom brokers allow any `https` URL, or `http` with `--allow-http`) |
| `--allow-http` | bool | `false` | Allow plain HTTP. By default, all `http` URLs (the broker, archive files) are upgraded to `https`, and redirects to `http` are refused; the upgrade never falls back to `http` |
| `--dry-run` | bool | `false` | Print the files to stream, and quit |
| `--type` | strings | `UPDATE` | Read only messages of given type(s), or `all` |
| `--skip` | strings | | Skip messages of given type(s) |
| `--pardon` | bool | `false` | Ignore input errors |
| `--no-seq` | bool | `false` | Overwrite input message sequence number |
| `--no-time` | bool | `false` | Overwrite input message time |
| `--no-tags` | bool | `false` | Drop input message tags |

## Examples

Updates originated by AS13335 over one hour, like
`bgpreader -w 1763971200,1763974800 -c rrc00 -t updates -a 13335`:

```bash
bgpipe -o \
    -- bgpstream -t 1763971200 -T 1763974800 -c rrc00 \
    -- grep 'as_origin == 13335'
```

The routing table of one RouteViews peer at 08:00, and its changes over the
next two hours:

```bash
bgpipe \
    -- bgpstream -c route-views2 -D rib-updates -t 2026-11-20T08:00:00Z -d 2h \
    -- grep 'tag[PEER_AS] == 6939' \
    -- write he-0800.mrt.gz
```

## See Also

[bgpkit](bgpkit.md),
[read](read.md),
[ris-live](ris-live.md),
[rv-live](rv-live.md),
[MRT files](../mrt.md),
[BGPStream](https://bgpstream.caida.org/),
[Stages overview](index.md)
