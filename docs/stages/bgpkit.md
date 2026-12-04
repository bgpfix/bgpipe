# bgpkit

Stream RIPE RIS and RouteViews MRT archives, found with BGPKIT Broker.

## Synopsis

```
bgpipe [...] -- bgpkit [OPTIONS]
```

## Description

The **bgpkit** stage asks the [BGPKIT Broker](https://bgpkit.com/broker) for
the public MRT files that cover a given time range, then streams them one after
another into the pipeline, straight from the
[RIPE RIS](https://www.ripe.net/analyse/internet-measurements/routing-information-service-ris)
and [RouteViews](https://www.routeviews.org/) archives (no local copies). The
broker indexes both projects within minutes of new files appearing, so the
stage also works for the recent past.

It works like [read](read.md) with the URLs filled in: the files are
decompressed on the fly and parsed as MRT (see [MRT files](../mrt.md)), and
the `read` options for message types and metadata apply. Each message is
[tagged](../tags.md) with `PEER_IP`, `PEER_AS`, and `COLLECTOR` (eg. `rrc00`
or `route-views2`), the same as [ris-live](ris-live.md), so that a pipeline
can move between live and historical data without changes.

The time range is set with two of `--start-ts`, `--end-ts`, and `--duration`,
or just `--start-ts` (until now) or just `--duration` (the most recent data).
Times are in UTC unless given with a zone, as RFC3339 (`2026-11-20T10:00:00Z`),
a date and time (`2026-11-20 10:00`), a date (`2026-11-20`), or a UNIX
timestamp. Messages from update dumps are trimmed to the exact range;
RIB dumps are streamed whole.

The files come in the broker order: by start time, a RIB dump before the update
dumps of the same time. With many collectors, the messages are ordered per
file, not globally: eg. a RouteViews 15-minute update dump comes in whole before
the RIPE RIS 5-minute dumps that start at the same time.

The stage logs the number of files and their total size before it starts. A
long range without `--collector` can easily mean tens of GB, as there are
dozens of collectors. Use `-n` (`--explain`) to check a pipeline without
querying the broker.

### Filtering

The stage selects whole files; filter the messages with [grep](grep.md) and
[drop](grep.md) (see [Filters](../filters.md)). For users of
[monocle](https://github.com/bgpkit/monocle), the selection options follow
`monocle search`, and its message filters translate as follows:

| monocle search | bgpipe filter |
|----------------|---------------|
| `-p PREFIX` | `prefix == PREFIX` |
| `-p PREFIX -s` (include super) | `prefix >= PREFIX` |
| `-p PREFIX -S` (include sub) | `prefix <= PREFIX` |
| `-p PREFIX -s -S` | `prefix ~ PREFIX` |
| `-o ASN` | `as_origin == ASN` |
| `-J ASN` | `tag[PEER_AS] == ASN` |
| `-j IP` | `tag[PEER_IP] == IP` |
| `-C COMMUNITY` | `community == "COMMUNITY"` |
| `-m a` / `-m w` | `reach` / `unreach` |
| `-a REGEX` | `aspath ~ "REGEX"` (see [AS Path](../filters.md#as-path)) |

NB: bgpipe filters whole BGP messages, not individual prefixes: a message that
announces many prefixes passes if any of them matches (or use `prefix[*]` to
require all), and keeps all of them.

## Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `-t`, `--start-ts` | string | | Start of the time range |
| `-T`, `--end-ts` | string | | End of the time range (default: start + duration, or now) |
| `-d`, `--duration` | string | | Length of the time range, eg. `30m`, `2h`, or `1d` |
| `-c`, `--collector` | strings | *(all)* | Collector(s), eg. `rrc00,route-views2` |
| `-P`, `--project` | string | *(both)* | `riperis` or `routeviews` |
| `-D`, `--dump-type` | string | `updates` | `updates`, `rib`, or `rib-updates` (both) |
| `--broker` | string | `https://api.bgpkit.com/v3/broker` | BGPKIT Broker API URL, eg. a [self-hosted](https://github.com/bgpkit/bgpkit-broker) instance |
| `--decompress` | string | `auto` | Decompression: `auto`, `gz`, `bzip2`, `zstd`, or `none` |
| `--format` | string | `mrt` | Data format, as in [read](read.md) |
| `--type` | strings | | Process only messages of given type(s) |
| `--skip` | strings | | Skip messages of given type(s) |
| `--pardon` | bool | `false` | Ignore input errors |
| `--no-seq` | bool | `false` | Overwrite input message sequence number |
| `--no-time` | bool | `false` | Overwrite input message time |
| `--no-tags` | bool | `false` | Drop input message tags |

## Examples

Who announced 1.1.1.0/24 (or a more specific) in the last hour, seen by two collectors:

```bash
bgpipe -o \
    -- bgpkit -d 1h -c rrc00,route-views2 \
    -- grep 'prefix <= 1.1.1.0/24'
```

Updates originated by AS13335 during an incident, from all RIPE RIS collectors:

```bash
bgpipe \
    -- bgpkit -P riperis -t '2026-11-20 10:00' -T '2026-11-20 10:30' \
    -- grep 'as_origin == 13335' \
    -- write cf-incident.json
```

The RIB of one peer at a moment, saved as MRT for later:

```bash
bgpipe \
    -- bgpkit -c rrc00 -D rib -t 2026-11-20T08:00:00Z -d 1m \
    -- grep 'tag[PEER_AS] == 6939' \
    -- write he-rib.mrt.gz
```

RPKI-invalid announcements over a day, with their collector and peer:

```bash
bgpipe \
    -- bgpkit -c rrc01 -t 2026-11-19 -d 1d \
    -- rov --invalid keep \
    -- grep 'tag[rov/status] == INVALID' \
    -- write invalid.json
```

## See Also

[read](read.md),
[ris-live](ris-live.md),
[rv-live](rv-live.md),
[MRT files](../mrt.md),
[BGPKIT Broker](https://github.com/bgpkit/bgpkit-broker),
[monocle](https://github.com/bgpkit/monocle),
[Stages overview](index.md)
