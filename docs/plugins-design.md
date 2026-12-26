# Runtime plugins: design

Status: accepted, for [issue 96](https://github.com/suprbdev/pdbcore/issues/96).
Step 1 of [Delivery](#delivery) is implemented here, in
[`plugin/loader`](../plugin/loader) and [`plugin/wasm`](../plugin/wasm). pdbq and pdbr
load plugins as of step 2; their changelogs say from which release. Connection fields
are step 3.

## Summary

Today a plugin is Go code compiled into a custom pdbq or pdbr binary. This
design lets the released binaries load plugins when they start.

- A plugin is a directory holding `plugin.yaml` and, when it needs code, one
  WebAssembly module. The module runs in the server's process under
  [wazero](https://github.com/wazero/wazero).
- Plugins get a contract of their own, which passes data and never Go types.
  It has four parts: smart tags, names, connection fields and a request hook.
- The operator lists each plugin in the configuration, pins it by hash and
  grants what it may do. Nothing is discovered or loaded by default.
- Plugins that supply SQL are fully trusted. The sandbox does not contain SQL.

The Go hook interfaces stay as they are, for plugins that need more than this.

## Why not the existing hook interfaces

`docs/plugins.md` in both products calls the Go interfaces the contract for
out-of-process plugins too. Three of the five cannot be:

| Hook | Obstacle |
|---|---|
| `CatalogHook` | None in principle. The catalog is versioned JSON, but 13.7 MB of it at 3,000 tables. |
| `InflectionHook` | `next` is a Go function. Passing the name it returns is enough. |
| `SchemaHook`, `APIHook` | They edit a live builder: maps of pointers, with functions inside. |
| `CompileHook` | It wraps a Go function over the query AST and the built schema. |
| `RequestHook` | `Operation` holds the AST and the schema, and the hook returns a `context.Context`. |

## Transport

WebAssembly under wazero, because the release artifacts rule out most of the
rest: they are built with `CGO_ENABLED=0`, run on a distroless static image and
include Windows. wazero is pure Go, and one module file serves every platform.

| Alternative | Why not |
|---|---|
| Go `plugin` package | Needs cgo and an identical toolchain and dependencies; does not support Windows. |
| Subprocess (`hashicorp/go-plugin`) | One binary per platform and no sandbox. A bare socket round trip took 20 µs, which adds about 1.7 s to an API build at 3,000 tables. |
| JavaScript (goja) | No build step for authors, but weaker isolation. Not measured. |
| Go interpreter (Yaegi) | Runs against the experimental Go API, so any minor release could break a plugin. |

## Plugin directory

```yaml
# plugin.yaml
api: 1
name: tenant_guard
version: 1.2.0
description: Requires a tenant claim and passes it to SQL.
products: [pdbq, pdbr]
priority: 300

settings:
  claim: {type: string, default: tenant, doc: Claim that names the tenant.}

module: {file: plugin.wasm, sha256: "<hash of plugin.wasm>"}

request:
  claims: [$claim]
  headers: [x-region]
  settings: [app.tenant]
```

| Key | Meaning |
|---|---|
| `api` | Contract version. The server refuses a version it does not support. |
| `name` | Snake case, unique among the loaded and built-in plugins. |
| `version`, `description` | Shown by `plugins list`. |
| `products` | Where the plugin may be loaded. Loading it elsewhere is an error. |
| `priority` | 51 to 999, default 300. Lower runs earlier and has the last word on a name. Smart comments run at 50, so `@fieldName` and `@foreignFieldName` always win; a name derived from `@name` is still offered to the plugin. |
| `settings` | Accepted settings: `type` (`string`, `int`, `bool`, `strings`), `default`, `required`, `doc`. One without a value is missing in the module. |
| `module` | The WebAssembly file and its hash. Needed by `names` and `request` only. |
| `tags`, `names`, `fields`, `request` | The four parts below. At least one is required. |

`$setting` stands for the value of a setting. It is replaced when the plugin
loads, and only in `request.claims` and in a field's `table`, `name`, `columns`
and `{{column:...}}`. In `request.claims`, a `strings` setting stands for all its
values.

Unknown keys are errors, as in the main configuration. The host reads each file
once, inside the plugin's directory only, and hashes the bytes it then uses.

## The contract

### Smart tags

```yaml
tags:
  - {table: "public.*_internal", tags: ["@omit"]}
  - {column: "public.*.password_hash", tags: ["@omit"]}
```

A plugin changes the catalog only by adding smart tags to tables, columns,
constraints and functions selected by pattern. It needs no module. Hiding then
goes through `@omit`, which both products already enforce on every surface.
`*` stands for any characters within one part of the name. A pattern without `*`
that matches nothing is logged as a warning, since it is probably a typo.

- **Allowed tags:** `@omit`, `@name`, `@fieldName`, `@foreignFieldName`,
  `@deprecated`, `@notNull`, `@nullable`, `@primaryKey`, `@unique`,
  `@foreignKey`, `@filterable`, `@sortable`, and `@behavior` with negative
  tokens, `+filterBy` or `+orderBy`. Any other tag is a load error.
- **A plugin cannot reveal what the database hides.** `@omit` is never undone by
  another tag. `@contract` and `+contract:<name>` are refused, because
  `+contract:public` would admit a table whose comment says `@contract internal`.
  `-contract:<name>` is allowed.
- **The database wins.** `@omit`, `@behavior`, `@unique` and `@foreignKey` add
  to the comment's own tags. Any other tag is dropped when the comment already
  has it, or its opposite (`@notNull` and `@nullable`). Between plugins, the one
  with the lower priority wins.
- **One tag at a time.** A tag with a line break is refused, and only
  `@fieldName` and `@foreignFieldName` may follow the `|` of a `@foreignKey`.
  Either could carry a tag past the list above.
- **Placement.** Tags go at the end of the comment's leading tag block. Tags
  after the description are not parsed.
- **Timing.** The overlay runs after introspection or `cache.Load`, and before
  `Contract.View`. Catalog hooks run after that, too late for contract tags. It
  must also run after `Catalog.Hash`: the watcher compares that hash with a
  freshly introspected catalog.
- `@enum` is refused because introspection has already consumed it.
- `tags` with `smart_comments` disabled is a startup error.

### Names

```yaml
names:
  pdbq: [field_name]
  pdbr: [resource_path, field_name]
```

The module is called once for each generated name of the listed kinds, with the
kind, the `inflect.Input` and the name the rest of the chain chose. It returns
the name to use. A kind the product does not have is a load error.

- The answer must depend on the arguments only. Every contract and every
  watch-mode rebuild asks again.
- An empty or invalid name, an error or a timeout **fails the build**. Keeping the default
  name would silently change the API. At startup the server exits; in watch mode
  it keeps serving the previous schema, as for any failed rebuild.
- After one failure the module is not called again in that build.
- One build has a total budget, `build_timeout`. The limit per call is not
  enough: 28,816 names at 100 ms each would take 48 minutes.
- `field_name` is 79% of the calls in pdbr, so plugins should not list it needlessly.

### Connection fields (pdbq, step 3)

Not implemented yet: until then `fields` is an unknown key and `sql` an unknown
grant.

```yaml
settings:
  table:  {type: string, required: true}
  column: {type: string, required: true}
  field:  {type: string, required: true}

fields:
  - table: $table
    name: $field
    type: Int!
    columns: [$column]
    args:
      - {name: atLeast, type: Int!, sql_type: int, default: 0, min: 0}
    cost: 10
    sql: |
      SELECT coalesce(sum({{column:$column}}), 0)
      FROM {{from}}
      WHERE {{where}} AND {{column:$column}} >= {{arg:atLeast}}
```

This is `SchemaBuilder.AddConnectionField` with a SQL template instead of a Go
function. The host fills in the template for each request, so no plugin code
runs and no module is needed.

| Placeholder | Becomes |
|---|---|
| `{{from}}`, `{{where}}`, `{{alias}}` | the connection's filtered rows |
| `{{column:NAME}}` | a reference to a column of those rows |
| `{{arg:NAME}}` | a bound parameter cast to `sql_type`, never text |
| `{{new:PREFIX}}` | an unused alias, the same one each time within a field |
| `{{order_by:ARG}}` | the `ORDER BY` of an argument taking the table's orderBy enum |

- `$setting` in `sql` outside `{{column:...}}` is an error, so a setting can never
  become raw SQL.
- `columns` lists every column whose values the field reveals. A schema that
  hides one of them does not get the field. The host logs that, and a field that
  no served schema gets is a startup error.
- `min` and `max` refuse a value with `invalid_argument`.
- Templates have no loops or conditions, so a field cannot take a list of columns
  from a setting.
- pdbr has no matching extension point. A plugin with `fields` cannot list it
  in `products`.

### Request hook

The module is called for every operation, where `RequestHook` runs today: after
authentication and before compilation.

| Sent to the module | |
|---|---|
| Operation | name and type in pdbq; path and method in pdbr |
| Contract | name, or empty |
| Targets | distinct root fields, resource or function |
| Role | database role |
| Claims | only those listed in `request.claims`, spelled as SQL sees them |
| Headers | only those listed in `request.headers` |

| Returned | |
|---|---|
| Reject | refuses the operation, with a reason and a message |
| Settings | transaction-local settings to add |
| Force transaction | runs the operation in a transaction |

- **Failures refuse the operation.** An error, timeout or malformed answer is
  logged in full and reaches the client as `internal`. The products must map it
  themselves: pdbq's `hookError` sends any other error's text to the client.
- **A rejection has a fixed code.** The client gets `operation_rejected` (403 in
  pdbr, where the code is new). The plugin's reason goes in a separate `reason`
  member, so it cannot pose as `invalid_token` or another code that clients act
  on. The message is cut at 1 KiB.
- **Settings are declared.** A name outside `request.settings` is an error. Each
  declared name must pass `pgexec.ValidateSetting`, and two plugins declaring
  the same one is a startup error.
- **Headers are declared.** `authorization`, `cookie` and `proxy-authorization`
  cannot be listed.
- A plugin cannot change the role or the claims in version 1.
- Plugins run in priority order, after the request hooks compiled into the product,
  so that they see the final role and claims. The first rejection ends the chain.
- Targets do not include nested relations or embedded resources. The hook is not a
  way to decide who may read a table.
- A message over 64 KiB is refused with `operation_rejected`. Targets are sent
  once each, so aliases cannot inflate it.

### Not in version 1

- Wrapping SQL compilation, or adding types, arguments or routes. These need the
  Go API.
- Tags computed by code. Patterns cover the known cases, and passing the catalog
  to a module has not been measured.
- A hook after the request, changing the role or claims, and outbound calls.

## Module interface

A module is a WASI preview 1 reactor. It exports its memory and:

| Export | Purpose |
|---|---|
| `pdb_api() i32` | contract version the module was built for |
| `pdb_alloc(size i32) i32` | address of an input buffer |
| `pdb_start(len i32) i64` | receives the settings, once per instance; returns an error text or nothing |
| `pdb_inflect(len i32) i64` | answers one name |
| `pdb_before_request(len i32) i64` | answers one request |

An `i64` result is an address in the high 32 bits and a length in the low 32.
The host checks every signature when it loads the module.

Messages are fields in a fixed order, with strings and lists prefixed by their
length. A naming message starts with the set of fields it holds, because most are
empty: leaving those out cut the time added to a build from 161 to 81 ms. JSON was
rejected on cost:

| Encoding, one naming call to a Go module | Without kill checks | With kill checks |
|---|---|---|
| Fixed-order fields | 0.32 µs | 2.3–2.5 µs |
| JSON | 9.7 µs | 52 µs |

Kill checks are how wazero stops a running module. They stay on and cannot be
configured away. With them off, a module in an endless loop froze the whole
server at the next garbage collection, timers included.

## Versioning

- `api` covers `plugin.yaml`, the exports and the messages. Any change to a
  message is a new version, because decoding is strict.
- A server supports the current version and the previous one, for at least two
  minor releases after a new version appears.
- The contract starts as experimental in both products. It becomes stable once
  the standard plugins have run on it for one minor release without a change.
- The Go API stays experimental and is independent of this.

## Configuration

```yaml
plugins:
  disabled: []
  load:
    - path: /plugins/tenant_guard
      sha256: "<hash of plugin.yaml>"
      allow: [request]
      settings: {claim: org_id}
  limits:
    memory_bytes: 67108864
    call_timeout: 100ms
    start_timeout: 5s
    build_timeout: 10s
    instances: 0
  cache_dir: ""
  unverified: false
```

| Key | Default | Meaning |
|---|---|---|
| `load[].path` | required | Plugin directory. |
| `load[].sha256` | required | Hash of `plugin.yaml`, which in turn holds the module's hash. |
| `load[].allow` | required | Grants: `tags`, `names`, `request`, and `sql` from step 3. |
| `load[].name` | from the plugin | Another name, to load one plugin twice with different settings. |
| `load[].priority` | from the plugin | Overrides the order. |
| `load[].settings` | `{}` | Checked against the plugin's `settings`. |
| `limits.memory_bytes` | 64 MiB | Per instance. |
| `limits.call_timeout` | `100ms` | One call. |
| `limits.start_timeout` | `5s` | Starting one instance. |
| `limits.build_timeout` | `10s` | All naming calls of one plugin in one build. |
| `limits.instances` | `0` | Calls at the same time per plugin; 0 means `GOMAXPROCS`. |
| `cache_dir` | off | Keeps compiled modules between starts. |
| `unverified` | `false` | Skips the hash check, for plugin development. Logs a warning at every start. |

- **Any plugin problem stops the server from starting:** a missing file, a wrong
  hash, a missing grant, an unknown setting, a failed start. No plugin is skipped.
- `plugins.disabled` accepts loaded plugins too. A product therefore calls
  `loader.Read` before `confx.ValidatePluginNames`. A disabled plugin is still
  checked, but not started.
- The section is `confx.PluginLoading`, which a product embeds next to
  `confx.Plugins`. It is separate so that a product that does not load plugins
  refuses the keys instead of ignoring them.
- `load` is set in the YAML file, not through the environment. The other keys
  follow the usual environment rules.
- Changes take effect on restart.

**Commands.** `plugins inspect DIR` prints what a plugin asks for and the
configuration entry to paste, without running it. `plugins list` adds the
version, hash and grants. `config validate` checks files, hashes, grants and
settings, also without running code. Every command that builds a schema loads
the plugins. `schema check` compares raw catalogs, so it does not notice a changed
plugin; compare `schema print` output in CI instead.

## Security

### What each grant allows a malicious plugin

| Grant | Worst case |
|---|---|
| `tags` | Hides or renames parts of the API, and opens filters and relations the database left opt-in. Cannot reveal anything hidden with `@omit` or kept out of a contract. |
| `names` | Renames anything it lists, for example swapping two field names so that clients read the wrong one. |
| `request` | Reads the listed claims and headers, refuses every operation, and sets the listed settings to any value. If row-level security policies read those settings, it decides what they see. |
| `sql` | **Everything the connection role can reach.** |

### SQL is not sandboxed

A `fields` template runs as the request's role, but it can change that role and
the claims. Tested on PostgreSQL 18, with a policy comparing `owner` to
`jwt.claims.sub`:

- A subquery calling `set_config('jwt.claims.sub', 'bob', true)` returned bob's
  rows to alice, within that same subquery.
- The changed claim stayed in force for the later statements of the transaction.
- `set_config('role', ...)` switched to another role granted to the connection
  role, and the next statement read a table only that role may read.

Neither obvious defence works. pdbcore itself applies the claims with
`set_config` after switching role, so the privilege cannot be revoked. Searching
templates for the name is easy to evade, because SQL can build and run SQL.

So `sql` means full trust, like code compiled into the binary. `plugins inspect`
and the startup log say so in those words, and the documentation tells operators
to read the templates.

### Rules for the host

1. A module gets no files, network, environment or arguments. Clock and random
   numbers are real: wazero's defaults are a fake clock and predictable bytes.
2. Memory, call time, start time, build time and message size are limited. An
   instance that fails or times out is replaced.
3. The host checks every address, length and message from a module.
4. Requests fail closed, and builds fail whole.
5. Output from a module is logged with the plugin's name, as one record of at most
   4 KiB per call. Errors never contain it.
6. `cache_dir` holds native code guarded only by a checksum against corruption.
   Whoever can write there can run code in the server. The host refuses a
   directory that holds anything another user owns or can write to, or a symbolic
   link. File modes say nothing on Windows, where this is up to the operator.
7. A sandbox escape would be a wazero bug. Its security releases are treated as
   pdbcore security releases.

Not defended against: timing side channels between a module and the server, and
a plugin that is slow on purpose. At 100 ms per call and 12 instances, one plugin
limits the server to 120 requests per second.

## Performance

Measured on an Apple M6 (12 threads), Go 1.27.5 and wazero 1.12.0. Linux and amd64
have not been measured. Naming figures come from full pdbr API builds of a synthetic
catalog, in a scratch copy of pdbr. The Go plugin gave every resource a prefix and
every field a camel case name; `tags` added no measurable time. The C figures are
from the prototype.

| | Limit | Go module | C module |
|---|---|---|---|
| Naming, added at 1,000 tables (23,634 names) | 100 ms | 81 ms | none measurable |
| Naming, added at 3,000 tables (70,889 names) | none | 278 ms | 36–40 ms |
| Request hook, p50, one caller | none | 10 µs | not measured |
| Request hook, p99, one caller | 100 µs | 66–86 µs | not measured |
| Request hook, p99, 12 callers | none | 164 µs | not measured |
| First load, 2 MB module | none | 264 ms, 17 ms cached | not measured |

pdbr's binary grows by 2.5 MB. An instance starts at 2.4 MiB and had
grown to 7 MiB after 60,000 requests.

**Go modules set the request limit.** It was 50 µs at first, which they miss: about
3% of calls take around 70 µs. The
share follows what the plugin allocates: 2% when it reuses the claims map, and
0.01% when it allocates nothing. Garbage collector settings do not fix it: with
`GOGC=400` and seven claims, p99 stayed at 73 µs. Smaller messages help the
median, not the tail: with three claims and a simpler hook, p50 was 4.5 µs and p99
still 64 µs.

**Languages differ more than expected.** Go's compiler produces code that passes
a kill check at nearly every function call and loop. Naming takes 2.5 to 8.8 µs per
call in Go, by how much the plugin does, and took 0.65 µs in C. The C module was assembled by hand to test this,
so a supported Rust SDK still has to confirm it.

**Memory is counted against the server.** wazero allocates it from the Go heap,
so it falls under `GOMEMLIMIT`. The worst case per plugin is `memory_bytes` times
`instances`: 768 MiB with the defaults on 12 threads. The host logs that figure
at startup and warns when all plugins together exceed a quarter of the limit.

**Metrics:** `<ns>_plugin_calls_total{plugin,hook,result}` and
`<ns>_plugin_call_duration_seconds{plugin,hook}`. The histogram has its own buckets,
from 1 µs to 100 ms: the default ones start at 5 ms.

## Delivery

| Step | Contents | Done when |
|---|---|---|
| 1 | pdbcore: plugin directory, configuration section, hashes, grants and limits; `tags`, `names` and `request` | Done: tests cover every host rule |
| 2 | pdbr and pdbq: `tags`, `names`, `request`, the commands and metrics | One plugin contract works in both products, tested against a database |
| 3 | pdbcore and pdbq: `fields` and the `sql` grant | The histogram of `examples/embed` works as a plugin with settings, and its CSV export with a fixed list of columns |
| 4 | Standard plugins and a Rust SDK, in a repository of their own | Each plugin is built, signed and tested against both products |

Candidates for step 4: naming presets, a request policy (required claims,
allowed operations) and a histogram field. Soft delete would need a row filter on
every read, which this contract does not have.

## Decisions

1. **The request hook may take 100 µs at p99 with one caller.** The first limit was
   50 µs, which Go plugins miss. 100 µs is small next to a database round trip. With
   every thread busy, p99 is 164 µs.
2. **`fields` ships although it is full trust, but as step 3,** after the sandboxed
   parts are in use. The alternative today is a custom binary, which is trusted just
   as much.
3. **The authors in mind write Go or Rust.** JavaScript under goja was not measured.
   It would be worth doing if most authors turn out to be PostGraphile users.
