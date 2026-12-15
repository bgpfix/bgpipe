# bgpkit

Stream historical BGP data from RIPE RIS and RouteViews, for a given time range.

## Synopsis

```
bgpipe [...] -- bgpkit [OPTIONS]
```

## Description

[RIPE RIS](https://www.ripe.net/analyse/internet-measurements/routing-information-service-ris)
and [RouteViews](https://www.routeviews.org/) run about 80 public BGP route
collectors, which peer with networks around the world and archive everything
they hear as [MRT files](../mrt.md), going back to 1999 (RIS) and 2001 (RouteViews).
The **bgpkit** stage queries the
[BGPKIT Broker](https://github.com/bgpkit/bgpkit-broker) index for the files
covering a time range, then streams them one after another into the pipeline,
straight from the archives (no local copies). New files are indexed within
minutes, so the stage also works for the recent past. If you know
[BGPStream](https://bgpstream.caida.org/), the idea is the same as `bgpreader`
with a time window: bgpkit selects the files, and the rest of the pipeline
filters and processes the messages. The [bgpstream](bgpstream.md) stage does
the same with the BGPStream Broker instead, and takes the same options.

The stage works like [read](read.md) with the URLs filled in: the files are
decompressed on the fly and parsed as MRT, and the `read` options for message
types and metadata apply. Unlike `read`, only UPDATE messages are passed by
default; use `--type all` to also get the OPEN, KEEPALIVE, and NOTIFY messages
recorded in update dumps (eg. to study session resets; RIPE RIS records them,
RouteViews update dumps hold UPDATEs only). A file that cannot be
downloaded is skipped, and one that ends early is read up to that point, both
with a warning, so a long stream does not stop on one bad file.

### Updates and RIB dumps

The collectors archive two kinds of files, selected with `--dump-type`:

| `--dump-type` | Files | RIPE RIS | RouteViews |
|---------------|-------|----------|------------|
| `updates` (default) | Update dumps: every UPDATE received from each peer | every 5 minutes | every 15 minutes |
| `rib` | RIB dumps: the full routing table of each peer at one moment | every 8 hours (00:00, 08:00, 16:00 UTC) | every 2 hours |
| `rib-updates` | Both kinds, in time order | | |

A RIB dump is a snapshot, not a message log: bgpipe turns it into UPDATEs, one
per peer for each prefix (or a few neighbouring prefixes with the same
attributes), as if every peer announced its whole table at once (see
[table dumps](../mrt.md#table-dumps)). It is large: a full table for each of
dozens of peers, ie. tens of millions of routes per collector.

With `rib-updates`, the stage streams both kinds of files that fall in the time
range; it does not look back for the last RIB dump before the start. To get
the routing state at some moment and the changes after it, start the time
range at a RIB dump time, eg. `-D rib-updates -t 2026-11-20T08:00Z -d 2h`
streams the 08:00 RIB dumps first, then all updates until 10:00. The stage
warns if the range holds no RIB dump.

### Time range

The time range is set with two of `--start-ts`, `--end-ts`, and `--duration`,
or just `--start-ts` (until now) or just `--duration` (the most recent data).
Times are in UTC unless given with a zone, as RFC3339 (`2026-11-20T10:00:00Z`),
a date and time (`2026-11-20 10:00`), a date (`2026-11-20`), or a UNIX
timestamp. The range includes its start but not its end, so consecutive ranges
(eg. `-t 10:00 -T 11:00`, then `-t 11:00 -T 12:00`) never repeat a message.
Messages from update dumps are trimmed to the exact range; RIB dumps are
streamed whole.

The files come in time order: by start time, a RIB dump before the update
dumps of the same time. With many collectors, the messages are ordered per
file, not globally: eg. a RouteViews 15-minute update dump comes in whole before
the RIPE RIS 5-minute dumps that start at the same time.

The stage logs the number of files and their total size before it starts. A
long range without `--collector` can easily mean tens of GB, as there are
dozens of collectors. To check first, use `--dry-run`: the stage prints the
files it would stream (start time, type, collector, rough size, and URL, one
per line) and bgpipe quits before anything else runs. Use `-n` (`--explain`)
to check a pipeline without querying the broker.

### Collectors and tags

Each message is [tagged](../tags.md) with the collector peer that sent it
(`PEER_IP`, `PEER_AS`) and the collector (`COLLECTOR`); messages from update
dumps also carry the collector side of the BGP session (`LOCAL_IP`,
`LOCAL_AS`). Collector names are the same as in [ris-live](ris-live.md) and
[rv-live](rv-live.md), so a pipeline can move between live and historical data
without changes:

| Project | `--project` | Collector names (`--collector` and `tag[COLLECTOR]`) |
|---------|-------------|------------------------------------------------------|
| RIPE RIS | `ris` | `rrc00` to `rrc26` |
| RouteViews | `rv` | `route-views2` to `route-views8`, and IXP collectors such as `linx`, `eqix`, `amsix.ams`, or `decix.fra` |

The broker calls some RouteViews collectors `route-views.NAME` (eg.
`route-views.linx`); the stage accepts both forms and always tags the short
one, as rv-live does. See the broker's
[collector list](https://api.bgpkit.com/v3/broker/collectors) for all names; an
unknown name finds no files.

### Filtering

The stage selects whole files; filter the messages with [grep](grep.md) and
[drop](grep.md) (see [Filters](../filters.md)). For users of
[monocle](https://github.com/bgpkit/monocle), the bgpkit options follow
`monocle search` (except `--project`, which takes `ris` or `rv`), and its
message filters translate as follows:

| monocle search | bgpipe filter |
|----------------|---------------|
| `-p PREFIX` | `prefix == PREFIX` |
| `-p PREFIX -s` (include super) | `prefix >= PREFIX` |
| `-p PREFIX -S` (include sub) | `prefix <= PREFIX` |
| `-p PREFIX -s -S` | `prefix ~ PREFIX` |
| `-o ASN` | `as_origin == ASN` |
| `-J ASN` | `tag[PEER_AS] == ASN` |
| `-j IP` | `tag[PEER_IP] == IP` |
| `-C A:B` | `community == "A:B"` |
| `-C A:B:C` | `large_community == "A:B:C"` |
| `-C A:*` / `-C *:B` | `community ~ "[^0-9]A:"` / `community ~ ":B[^0-9]"` |
| `-m a` / `-m w` | `reach` / `unreach` |
| `-a REGEX` | `aspath ~ "REGEX"`, with `,` between ASNs instead of spaces (see [AS Path](../filters.md#as-path)) |
| `-o 1,2` (any of) | `as_origin == 1 \|\| as_origin == 2` |
| `-o '!ASN'` (exclude) | `!(as_origin == ASN)` |

NB: bgpipe filters whole BGP messages, not individual prefixes: a message that
announces many prefixes passes if any of them matches (or use `prefix[*]` to
require all), and keeps all of them.

## Options

| Option | Type | Default | Description |
|--------|------|---------|-------------|
| `-t`, `--start-ts` | string | | Start of the time range |
| `-T`, `--end-ts` | string | | End of the time range, excluded (default: start + duration, or now) |
| `-d`, `--duration` | string | | Length of the time range, eg. `30m`, `2h`, or `1d` |
| `-c`, `--collector` | strings | *(all)* | Collector(s), eg. `rrc00,linx,route-views2` |
| `-P`, `--project` | string | *(both)* | `ris` (RIPE RIS) or `rv` (RouteViews) |
| `-D`, `--dump-type` | string | `updates` | `updates`, `rib`, or `rib-updates` (both) |
| `--broker` | string | `https://api.bgpkit.com/v3/broker` | BGPKIT Broker API URL, eg. a [self-hosted](https://github.com/bgpkit/bgpkit-broker) instance (the default public broker is restricted to `*.ris.ripe.net` and `*.routeviews.org` archive URLs; custom brokers allow any `https` URL, or `http` with `--allow-http`) |
| `--allow-http` | bool | `false` | Allow plain HTTP. By default, all `http` URLs (the broker, archive files) are upgraded to `https`, and redirects to `http` are refused; the upgrade never falls back to `http` |
| `--dry-run` | bool | `false` | Print the files to stream, and quit |
| `--type` | strings | `UPDATE` | Read only messages of given type(s), or `all` |
| `--skip` | strings | | Skip messages of given type(s) |
| `--pardon` | bool | `false` | Ignore input errors |
| `--no-seq` | bool | `false` | Overwrite input message sequence number |
| `--no-time` | bool | `false` | Overwrite input message time |
| `--no-tags` | bool | `false` | Drop input message tags |

## Examples

List the files for a time range, without streaming them:

```bash
bgpipe -- bgpkit -c rrc00,linx -D rib-updates -t '2026-12-06 07:50' -d 20m --dry-run
```

```
2026-12-06T07:45:00Z updates linx            6.5MB https://archive.routeviews.org/route-views.linx/bgpdata/2026.12/UPDATES/updates.20261206.0745.bz2
2026-12-06T07:50:00Z updates rrc00           4.2MB https://data.ris.ripe.net/rrc00/2026.12/updates.20261206.0750.gz
2026-12-06T07:55:00Z updates rrc00           4.2MB https://data.ris.ripe.net/rrc00/2026.12/updates.20261206.0755.gz
2026-12-06T08:00:00Z rib     linx          188.7MB https://archive.routeviews.org/route-views.linx/bgpdata/2026.12/RIBS/rib.20261206.0800.bz2
2026-12-06T08:00:00Z rib     rrc00         448.8MB https://data.ris.ripe.net/rrc00/2026.12/bview.20261206.0800.gz
...
```

Who announced 1.1.1.0/24 (or a more specific) in the last hour, seen by two collectors:

```bash
bgpipe -o \
    -- bgpkit -d 1h -c rrc00,route-views2 \
    -- grep 'prefix <= 1.1.1.0/24'
```

Updates originated by AS13335 during an incident, from all RIPE RIS collectors:

```bash
bgpipe \
    -- bgpkit -P ris -t '2026-11-20 10:00' -T '2026-11-20 10:30' \
    -- grep 'as_origin == 13335' \
    -- write cf-incident.json
```

The routing table of one peer at 08:00, and its changes over the next two hours:

```bash
bgpipe \
    -- bgpkit -c rrc00 -D rib-updates -t 2026-11-20T08:00:00Z -d 2h \
    -- grep 'tag[PEER_AS] == 6939' \
    -- write he-0800.mrt.gz
```

RPKI-invalid announcements over a day, with their collector and peer:

```bash
bgpipe \
    -- bgpkit -c rrc01 -t 2026-11-19 -d 1d \
    -- rov --invalid keep \
    -- grep 'tag[rov/status] == INVALID' \
    -- write invalid.json
```

Sessions closed by peers of a RIPE RIS collector, with the reason:

```bash
bgpipe -o \
    -- bgpkit -c rrc00 -d 6h --type NOTIFY
```

## See Also

[bgpstream](bgpstream.md),
[read](read.md),
[ris-live](ris-live.md),
[rv-live](rv-live.md),
[MRT files](../mrt.md),
[Message tags](../tags.md),
[BGPKIT Broker](https://github.com/bgpkit/bgpkit-broker),
[Broker API](https://api.bgpkit.com/docs),
[monocle](https://github.com/bgpkit/monocle),
[Stages overview](index.md)
