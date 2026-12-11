# Message Filters

Filters let you select BGP messages based on type, prefixes, AS path, origin, MED, LOCAL_PREF, communities, tags, and more.
They are used by the [`grep`](stages/grep.md) and [`drop`](stages/grep.md) stages, and by the `--if` and `--of` options on any stage.

- `grep FILTER`: keep only matching messages
- `drop FILTER`: remove matching messages
- `STAGE --if FILTER`: skip stage processing for non-matching messages (input filter)
- `STAGE --of FILTER`: drop non-matching stage output (output filter)

## Quick Examples

```bash
# keep only IPv6 updates from AS65000
bgpipe -o read updates.mrt.gz -- grep 'ipv6 && as_origin == 65000'

# drop non-IPv6 updates where AS_PATH ends with ASN matching 204xxx
bgpipe -o read updates.mrt.gz -- drop '!ipv6 && aspath ~ ,204[0-9]+$'

# only for UPDATEs from AS15169, keep those with prefixes overlapping 8.0.0.0/8
bgpipe -o read updates.mrt.gz -- grep --if 'as_origin == 15169' 'prefix ~ 8.0.0.0/8'

# drop routes with long AS paths or incomplete origin
bgpipe -o read updates.mrt.gz -- drop 'aspath_len > 10 || origin == incomplete'

# keep only routes with local_pref above default
bgpipe -o read updates.mrt.gz -- grep 'local_pref > 100'
```

## Syntax

A filter is one or more expressions chained with `&&` (AND) and `||` (OR):

```
[!] attribute[index] [operator value] [&& | ||] ...
```

- `( ... )` - group expressions
- `!` - negate an expression
- `attribute` - what to test (e.g., `prefix`, `aspath`, `community`)
- `[index]` - optional selector within the attribute
- `operator value` - comparison; some attributes can be tested for existence
  by omitting it (see the per-attribute sections below); `prefix` cannot

### Operators

| Operator  | Aliases  | Meaning                                  |
|-----------|----------|------------------------------------------|
| `==`      | `=`      | Equal                                    |
| `!=`      | `=!`     | Not equal                                |
| `<`       |          | Less than (attribute-specific semantics) |
| `<=`      |          | Less than or equal                       |
| `>`       |          | Greater than (attribute-specific semantics) |
| `>=`      |          | Greater than or equal                    |
| `~`       |          | Match (attribute-specific: overlap, regex, containment) |
| `!~`      | `~!`     | Negative match                           |

### Values

- Unquoted tokens: `65000`, `8.0.0.0/8`, `UPDATE`
- Quoted strings: `"65000:100"` (supports `\\` escaping)
- Numbers: integers, floats, hex (`0x...`)

### Important Notes

- Most attributes apply to **UPDATE messages only**. Non-UPDATE messages (OPEN, KEEPALIVE, etc.) evaluate to `false` for UPDATE-only attributes. Use `type` conditions for non-UPDATE matching.
- The `~` operator uses **Go regexp syntax** (not shell globs) when matching strings.
- `&&` and `||` are evaluated **left to right** with short-circuit. Use parentheses for explicit grouping when mixing operators: `(A && B) || C` instead of `A && B || C`.

## Attributes

### Message Type

| Attribute    | Operators | Description                              |
|-------------|-----------|------------------------------------------|
| `type`      | `==`, `!=` | Explicit type comparison: `UPDATE`, `OPEN`, `KEEPALIVE`, `NOTIFY`, `REFRESH` |

**Shortcuts** (no operator needed):

| Shortcut    | Equivalent           |
|-------------|----------------------|
| `update`    | `type == UPDATE`     |
| `open`      | `type == OPEN`       |
| `keepalive` | `type == KEEPALIVE`  |
| `notify`, `notification` | `type == NOTIFY` |
| `refresh`, `route_refresh` | `type == REFRESH` |

Examples:

```text
update                     # match UPDATE messages
open || keepalive          # match session control messages
!update                    # match everything except UPDATEs
type == NOTIFY             # match NOTIFICATION messages
```

### Address Family

| Attribute | Operators | Description                              |
|-----------|-----------|------------------------------------------|
| `af`      | `==`, `!=` | Address family (AFI/SAFI). |

**Shortcuts:**

| Shortcut | Equivalent           |
|----------|----------------------|
| `ipv4`   | `af == IPV4/UNICAST` |
| `ipv6`   | `af == IPV6/UNICAST` |

The `af` value can match by full AFI/SAFI (e.g., `IPV4/UNICAST`), by AFI alone (e.g., `IPV4`), or by SAFI alone (e.g., `UNICAST`).

Examples:

```text
ipv4 && update                   # IPv4 unicast updates
ipv6                             # IPv6 unicast
af == IPV4/FLOWSPEC              # IPv4 Flowspec
af == IPV6                       # any IPv6 (unicast, multicast, etc.)
af != UNICAST                    # non-unicast SAFI (e.g., flowspec, multicast)
```

### Prefixes (NLRI)

| Attribute | Operators                    | Description                            |
|-----------|------------------------------|----------------------------------------|
| `prefix`  | `==`, `~`, `<`, `<=`, `>`, `>=` | Any prefix (reach or unreach)      |
| `reach`   | `==`, `~`, `<`, `<=`, `>`, `>=` | Announced prefixes only            |
| `unreach` | `==`, `~`, `<`, `<=`, `>`, `>=` | Withdrawn prefixes only            |

Prefixes include both classic IPv4 NLRI and MP-BGP (MP_REACH/MP_UNREACH) prefixes.

**Operator semantics for prefixes:**

| Operator | Meaning                                                                 |
|----------|-------------------------------------------------------------------------|
| `==`     | Exact match: same address and prefix length                             |
| `~`      | Overlap: message prefix and reference prefix overlap in any way         |
| `<`      | Message prefix is **more specific** (longer) than reference, and overlaps |
| `<=`     | Message prefix is more specific or equal, and overlaps                  |
| `>`      | Message prefix is **less specific** (shorter) than reference, and overlaps |
| `>=`     | Message prefix is less specific or equal, and overlaps                  |

By default, a match succeeds if **any** prefix in the message matches. Use `prefix[*]` to require **all** prefixes to match.

Examples:

```text
prefix ~ 8.0.0.0/8             # any prefix overlapping 8.0.0.0/8
reach == 203.0.113.0/24        # exact announcement
unreach ~ 2001:db8::/32        # any IPv6 withdrawal overlapping 2001:db8::/32
prefix < 10.0.0.0/8            # more specific than /8 (e.g., 10.1.0.0/16)
prefix > 10.1.0.0/16           # less specific than /16 (e.g., 10.0.0.0/8)
prefix[*] ~ 8.0.0.0/8          # ALL prefixes in message overlap 8.0.0.0/8
```

### Next-Hop

| Attribute    | Operators                    | Description              |
|-------------|------------------------------|--------------------------|
| `nexthop`   | `==`, `~`, `<`, `<=`, `>`, `>=` | Next-hop IP address  |
| `nh`        | *(alias for `nexthop`)*      |                          |

**Operator semantics for next-hop:**

| Operator | Meaning                                               |
|----------|-------------------------------------------------------|
| `==`     | Exact IP address match                                |
| `~`      | Next-hop is **contained** in the given CIDR prefix    |
| `<`, `<=`, `>`, `>=` | Numeric IP address comparison            |

Examples:

```text
nh == 192.0.2.1                # exact next-hop match
nexthop ~ 2001:db8::/64        # next-hop within this IPv6 prefix
nexthop ~ 0.0.0.0/0            # any IPv4 next-hop (use bare "nexthop" for IPv4 or IPv6)
```

### AS Path

| Attribute      | Operators                    | Description                     |
|---------------|------------------------------|---------------------------------|
| `aspath`      | `==`, `~`, `<`, `<=`, `>`, `>=` | Full AS_PATH                |
| `aspath[N]`   | `==`, `<`, `<=`, `>`, `>=`  | Specific hop by index           |
| `aspath[*]`   | `==`, `<`, `<=`, `>`, `>=`  | Any hop matches                 |
| `as_origin`   | `==`, `<`, `<=`, `>`, `>=`  | Origin AS (last hop, index -1)  |
| `as_upstream`  | `==`, `<`, `<=`, `>`, `>=` | Upstream of origin (index -2)   |
| `as_peer`     | `==`, `<`, `<=`, `>`, `>=`  | Peer AS (first hop, index 0)    |
| `aspath_len`  | `==`, `<`, `<=`, `>`, `>=`  | AS_PATH length (hop count)      |
| `aspath_hops` | `==`, `<`, `<=`, `>`, `>=`  | Unique consecutive hops (ignores prepending) |

`as_path`, `as_path_len` and `as_path_hops` are accepted as aliases.

**Index rules:**

- Positive: `aspath[0]` is the first (leftmost) AS, `aspath[1]` is second, etc.
- Negative: `aspath[-1]` is the last (origin) AS, `aspath[-2]` is the upstream, etc.
- Wildcard: `aspath[*]` matches if **any** hop satisfies the comparison.

**Operator semantics:**

| Operator | Without index                          | With index                       |
|----------|----------------------------------------|----------------------------------|
| (none)   | AS_PATH exists and is non-empty        | -                                |
| `==` (int) | **Any hop** equals the value         | Specific hop equals the value    |
| `==` (string) | Full path string matches exactly | -                                |
| `~` (regex) | Regex match on JSON path text       | -                                |
| `<`, `<=`, `>`, `>=` | **Any hop** ASN satisfies comparison | Specific hop ASN satisfies comparison |

The `~` regex matches against the JSON representation of the AS path (comma-separated ASNs without brackets).
NB: this is not the Cisco/Juniper AS-path regex dialect: `_` is a literal underscore, so `_13335$` matches nothing,
and an unanchored ASN also matches longer ones (`13335$` matches AS213335). Delimit each ASN with `,`, `^`, or `$`,
or better use `aspath == ASN` and `as_origin == ASN` where possible.

Examples:

```text
as_origin == 15169             # originated by AS15169
as_peer != 64512               # peer is not AS64512
aspath[1] == 3356              # second hop is AS3356
aspath[-2] == 3356             # upstream of origin is AS3356
aspath == 15169                # AS15169 appears anywhere in the path
aspath ~ "(^|,)3356,15169$"    # AS15169 originates via AS3356
aspath ~ "^15169,"             # path starts with AS15169
aspath_len > 5                 # reject long paths
aspath_len == 0                # no AS_PATH (direct peering or incomplete)
aspath_hops == 1               # single unique origin
aspath[*] > 64511              # any hop ASN > 64511
```

### Origin

| Attribute | Operators | Description                              |
|-----------|-----------|------------------------------------------|
| `origin`  | `==`, `!=` | BGP ORIGIN attribute                   |

Values: `igp` (or `i`, `0`), `egp` (or `e`, `1`), `incomplete` (or `?`, `2`).

Without an operator, tests for the attribute's existence.

Examples:

```text
origin == igp                  # originated via IGP
origin != incomplete           # not incomplete origin
origin                         # has ORIGIN attribute set
```

### MED

| Attribute       | Operators                    | Description              |
|-----------------|------------------------------|--------------------------|
| `med`           | `==`, `<`, `<=`, `>`, `>=`   | Multi-Exit Discriminator |
| `metric`        | *(alias for `med`)*          |                          |

Without an operator, tests for the attribute's existence.

Examples:

```text
med == 0                       # MED is zero
med > 100                      # MED above 100
med                            # has MED attribute
```

### LOCAL_PREF

| Attribute       | Operators                    | Description              |
|-----------------|------------------------------|--------------------------|
| `local_pref`    | `==`, `<`, `<=`, `>`, `>=`   | LOCAL_PREF value         |
| `localpref`     | *(alias for `local_pref`)*   |                          |

Without an operator, tests for the attribute's existence.

Examples:

```text
local_pref == 100              # default local preference
local_pref > 100               # preferred routes
localpref <= 50                # low-preference routes
```

### OTC (Only To Customer)

| Attribute          | Operators                    | Description              |
|--------------------|------------------------------|--------------------------|
| `otc`              | `==`, `<`, `<=`, `>`, `>=`   | OTC attribute (RFC 9234) |
| `only_to_customer` | *(alias for `otc`)*          |                          |

Without an operator, tests for the attribute's existence.

Examples:

```text
otc                            # has OTC attribute
otc == 65001                   # OTC value is 65001
```

### Communities

| Attribute                         | Operators     | Description                |
|-----------------------------------|---------------|----------------------------|
| `community`, `com`                | `==`, `~`     | Standard communities       |
| `ext_community`, `ext_com`, `com_ext` | `==`, `~` | Extended communities       |
| `large_community`, `large_com`, `com_large` | `==`, `~` | Large communities    |

**Operator semantics:**

| Operator | Meaning                                                           |
|----------|-------------------------------------------------------------------|
| (none)   | Community attribute exists (has any value)                        |
| `==`     | Message has an exact community value                              |
| `~`      | Regex match against **JSON text** of all communities              |

The `~` regex matches against the JSON representation. For standard communities, this is `"ASN:VALUE"` strings. For extended communities, the JSON contains the full structure with type names like `TARGET`, `IP4_TARGET`, etc. (see [JSON Format](json-format.md#communities)).

Examples:

```text
community                      # has any standard community
community == "3356:100"        # has exact community 3356:100
community ~ "3356:"            # any community with ASN 3356
community !~ "3356:"           # no standard community from ASN 3356
com_large ~ "1234:5678:9"      # large community matching pattern
ext_community ~ "TARGET"       # has any Route Target extended community
```

### Bogons

| Attribute      | Operators | Description                                                     |
|----------------|-----------|-----------------------------------------------------------------|
| `bogon_asn`    | (none)    | An AS_PATH hop is a bogon ASN                                   |
| `bogon_prefix` | (none)    | An announced prefix is within a bogon block                     |

Bogon ASNs must not be in the global routing table: `0`, `23456` (AS_TRANS),
`64496`-`131071` (documentation, private, reserved), and `4200000000` and above
(private) -- see [RFC 5398](https://datatracker.ietf.org/doc/html/rfc5398),
[RFC 6996](https://datatracker.ietf.org/doc/html/rfc6996) and
[RFC 7300](https://datatracker.ietf.org/doc/html/rfc7300). The AS_PATH is merged
with AS4_PATH first, so AS_TRANS from an old 2-byte speaker is not a bogon.

Bogon prefixes are the special-purpose blocks of
[RFC 6890](https://datatracker.ietf.org/doc/html/rfc6890), eg. `10.0.0.0/8`,
`192.168.0.0/16`, `100.64.0.0/10`, `192.0.2.0/24`, `224.0.0.0/3`, `fc00::/7`,
`2001:db8::/32`. A prefix matches if it is within a block: `0.0.0.0/0` does not.

```text
bogon_asn                      # eg. AS_PATH 20912 3269 65101 (a private ASN leaked)
bogon_prefix || bogon_asn      # anything that must not be on the Internet
```

### Tags

| Attribute       | Operators     | Description                          |
|-----------------|---------------|--------------------------------------|
| `tag`, `tags`   | `==`, `~`     | Pipeline metadata tags               |
| `tag[KEY]`      | `==`, `~`     | Specific tag by key name             |

Tags are key-value pairs attached to messages by stages, eg. `PEER_AS` by `ris-live`, or `rov/status` by `rov`: see [Message Tags](tags.md) for the common ones. KEY is written as-is, without quotes: letters, digits and `_ . : / -` only.

Tag filters work on **all message types** (not just UPDATEs).

| Operator | Without index                         | With `[KEY]`                        |
|----------|---------------------------------------|-------------------------------------|
| (none)   | Any tag has a non-empty value         | Tag KEY has a non-empty value       |
| `==`     | Any tag value equals the string       | Tag KEY equals the string           |
| `~`      | Any tag value matches the regex       | Tag KEY matches the regex           |

Examples:

```text
tag[rov/status] == INVALID     # RPKI validation failed
tag[PEER_AS] == "8218"         # from RIS peer AS8218
tags[region] ~ "^eu-"          # region tag starts with "eu-"
tag[rov/status] != VALID       # anything except VALID
```

### Message Metadata

These attributes work on **all message types** (not just UPDATEs).

| Attribute              | Operators                    | Description              |
|------------------------|------------------------------|--------------------------|
| `dir`, `direction`     | `==`, `!=`                   | Message direction (`L` or `R`) |
| `seq`, `sequence`      | `==`, `<`, `<=`, `>`, `>=`   | Message sequence number  |
| `time`, `timestamp`    | `==`, `<`, `<=`, `>`, `>=`, `~` | Message timestamp     |

The `time` attribute compares against timestamps. Values are parsed flexibly (e.g., `"2023-03-01"`, `"2023-03-01T12:30:45.000"`). The `~` operator matches against the ISO 8601 string representation.

Without an operator, tests for a non-zero value.

Examples:

```text
dir == L                       # messages flowing left
dir != R                       # messages not flowing right
seq > 100                      # sequence number above 100
time > "2023-01-01"            # after January 1, 2023
time ~ "^2023-03"              # any time in March 2023
```

### JSON Path Extraction

These attributes extract values from the message's JSON representation. The `json` attribute works on **all message types**, whereas the `attr` attribute works for UPDATEs only.

| Attribute           | Operators                          | Description                   |
|---------------------|------------------------------------|-------------------------------|
| `json[PATH]`        | `==`, `<`, `<=`, `>`, `>=`, `~`    | Extract value at JSON path    |
| `attr[ATTR.PATH]`   | `==`, `<`, `<=`, `>`, `>=`, `~`    | Shortcut for attribute values |

The `json` attribute uses a dot-separated path to navigate the message data JSON (type-specific representation). The `attr` attribute is a convenience shortcut: `attr[ORIGIN]` is equivalent to `json[attrs.ORIGIN.value]`, and `attr[MP_REACH.af]` is equivalent to `json[attrs.MP_REACH.value.af]`.

**Array indexing:** Numeric path segments are treated as array indices. For example, `json[reach.0]` accesses the first element of the `reach` array, and `attr[COMMUNITY.0]` accesses the first community value.

Attribute names in `attr[...]` are case-insensitive and resolved against known BGP attribute codes (with or without `ATTR_` prefix).

Without an operator, tests for the path's existence. Numeric comparisons (`<`, `<=`, `>`, `>=`) parse the extracted value as a number.

Examples:

```text
json[attrs.ORIGIN.value] == IGP        # ORIGIN is IGP
json[attrs.MED.value] > 100            # MED value above 100
json[reach.0] ~ "10\."                 # first announced prefix starts with 10.
attr[ORIGIN] == IGP                    # same as json[attrs.ORIGIN.value] == IGP
attr[MED] > 100                        # same as json[attrs.MED.value] > 100
attr[COMMUNITY.0] ~ "^3356:"           # first community is from AS3356
attr[MP_REACH.af] == "IPV4/FLOWSPEC"   # MP_REACH address family
```

## Operator Compatibility

Not all operators work with all attributes. This table summarizes:
`!=` and `!~` are supported wherever `==` and `~` are supported (they are parsed as negated forms).

| Attribute        | `==` | `<` `<=` `>` `>=` | `~` `!~`  |
|------------------|------|--------------------|-----------|
| `type`           | yes  |                    |           |
| `af`             | yes  |                    |           |
| `prefix`         | yes  | yes (specificity)  | yes (overlap) |
| `nexthop`        | yes  | yes (numeric IP)   | yes (containment) |
| `aspath`         | yes  | yes (ASN value)    | yes (regex) |
| `aspath_len`     | yes  | yes (hop count)    |           |
| `aspath_hops`    | yes  | yes (hop count)    |           |
| `origin`         | yes  |                    |           |
| `med`            | yes  | yes (uint32)       |           |
| `local_pref`     | yes  | yes (uint32)       |           |
| `otc`            | yes  | yes (uint32)       |           |
| `community`      | yes  |                    | yes (regex) |
| `ext_community`  | yes  |                    | yes (regex) |
| `large_community`| yes  |                    | yes (regex) |
| `tag`            | yes  |                    | yes (regex) |
| `dir`            | yes  |                    |           |
| `seq`            | yes  | yes (int64)        |           |
| `time`           | yes  | yes (timestamp)    | yes (regex) |
| `json`           | yes  | yes (numeric)      | yes (regex) |
| `attr`           | yes  | yes (numeric)      | yes (regex) |

## See Also

- [grep / drop](stages/grep.md) - Stages that use filters
- [JSON Format](json-format.md) - BGP message JSON structure (community `~` matches against this)
- [Examples](examples.md) - Practical bgpipe pipelines
