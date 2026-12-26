# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
as described in [docs/compatibility.md](docs/compatibility.md).

Entries up to and including the latest 0.x release below were seeded from the
GitHub release notes; the Unreleased section is maintained by hand and
becomes the release notes of the next tag.

## [Unreleased]

## [0.29.0] - 2026-12-26

### Added

- `loader.Inspect` prints what a plugin asks for and the configuration that loads
  it, `Plugins.List` describes the loaded plugins, and `metrics.RegisterPlugins` /
  `RegisterPluginsOn` export their calls.

### Changed

- `loader.Plugins.Start` takes an `Observer` of every plugin call, which may be nil.

### Fixed

- `plugin/loader`: a server could refuse to start when another one was writing to
  the same `plugins.cache_dir`.

## [0.28.0] - 2026-12-26

### Added

- `plugin/loader` and `plugin/wasm`: load plugins when a server starts instead of
  compiling them in. A plugin is a directory with a `plugin.yaml` and an optional
  WebAssembly module, which runs sandboxed under wazero. It can add smart tags,
  change names and refuse requests. `plugin/wasm/guest` is the Go SDK. The products
  do not use it yet; `docs/plugins-design.md` describes the contract (#96).
- `confx.PluginLoading`: the configuration section of loaded plugins, with
  `DefaultPluginLoading` and `ValidatePluginLoading`. `confx.Plugins` is unchanged.
- `smarttags.Append`: adds tags to the tag block of a comment.

## [0.27.1] - 2026-12-22

### Changed

- `tune`: `Report.MetricsNamespace`, set from `Input.MetricsNamespace` by the
  product, names the metric in the closing advice of `WriteText`. Its second
  parameter is now the metrics namespace, and `""` uses the report's, so that
  a program embedding pdbq or pdbr keeps the product's metric name; passing the
  program's own name gave a metric that does not exist (#119).

## [0.27.0] - 2026-12-21

### Added

- `pgexec.ReadConnectionLimits`: the server's `max_connections`, its reserved
  connections, the login role's connection limit and the connections in use.
  `PoolWarnings` names a pool larger than those limits.
- `tune`: `Suggest` turns what `DetectHost` and `DetectServer` read, the
  database's CPU count and the number of instances into suggested values for
  `database.max_conns`, `GOMAXPROCS`, `GOGC`, `GOMEMLIMIT` and `jit`, for one of
  four goals, each with its reason and whether it rests on something detected,
  given or assumed. Products add their own settings to the `Report` before
  writing it as text or JSON.
  `ConnectionBudget` gives the connections a role can use, the `measured` basis,
  `Report.Replace` and `Report.Sections` serve products that measure.
- `memlimit.Values`: the values `FitLimit` sets for a memory limit.

## [0.26.0] - 2026-12-21

### Added

- `memlimit`: `FitLimit` sets `GOMEMLIMIT` to the cgroup memory limit less the
  larger of 20% and 64 MiB, and `GOGC` to 400, so that garbage collection takes
  less CPU in a container with a memory limit of 128 MiB or more. Values already
  set are kept. `Limit` reads the limit (cgroup v1 and v2).

## [0.25.0] - 2026-12-21

### Added

- `pgexec.QueryConn`: `QueryTx` on a connection the caller holds.
- `pgexec.TxOptions.Snapshot`: `RunTx`, `QueryTx` and `QueryConn` can read the
  snapshot another transaction exported with `pg_export_snapshot()`.

## [0.24.0] - 2026-12-21

### Added

- `introspect.Column.Unique`: the database keeps the column's non-NULL values
  distinct, whatever the transaction is doing. Deferrable, partial,
  multi-column and expression keys, keys of inheritance parents and keys
  declared by a smart tag do not count, so a compiler can rely on it.
- `introspect.Column.NondeterministicCollation`: strings that differ can be
  equal in the column.

### Changed

- **Breaking:** `CatalogFormatVersion` is 12. Regenerate schema caches with
  `pdbq schema dump` or `pdbr schema dump`.

## [0.23.0] - 2026-12-21

### Added

- `maxprocs`: `FitQuota` sets `GOMAXPROCS` to 1 under a cgroup CPU quota of one
  CPU or less. The Go runtime never goes below 2 there, so a busy server used
  up its quota early in each 100 ms period and was stopped for the rest of it.
  `Quota` returns the quota (cgroup v1 and v2).

## [0.22.0] - 2026-12-21

### Added

- `@foreignKey` is read on composite types
  (`COMMENT ON TYPE spot_match IS '@foreignKey (spot_id) references spot (id)|@fieldName spot'`)
  and fills the new `introspect.Composite.ForeignKeys`, from which the
  products can generate relations from a value to the row it references. The
  tag used to be ignored without a warning; an unusable one is now logged, as
  on tables. `contract` views drop the keys referencing hidden tables.
- `introspect.Composite.Comment`: the type's comment.

### Changed

- **Breaking:** `CatalogFormatVersion` is 11. Regenerate schema caches with
  `pdbq schema dump` or `pdbr schema dump`.

## [0.21.0] - 2026-12-21

### Added

- `@behavior +*` (PostGraphile V5) on an `@enum` table keeps the table and the
  foreign keys referencing it in the catalog next to its enum, for lookup
  tables that carry labels, units or sort orders
  ([#99](https://github.com/suprbdev/pdbcore/issues/99)). Referencing columns
  are still typed as the enum; the table's own value column stays text. A bare
  `@omit` or `-*` takes precedence. `smarttags.Tags.KeepsEnumTable` reads the
  tag and `Check` knows it; on other objects `+*` is still reported as unknown.
- `introspect.Catalog.HasEnumTable`: whether a table-backed enum's table is in
  the catalog too, in which case the products must name the two apart.

### Changed

- `introspect.Catalog.Enum` does not return the enum of an `@enum` table that
  is in the catalog, as the name then means the table's row type. Use
  `EnumByRef`.

## [0.20.0] - 2026-12-21

### Added

- `pgexec.Identity.Settings`: further transaction-local settings
  (`app.locale`, `timezone`) applied with the role and claims by `RunTx`,
  `QueryTx` and `ApplyIdentity`. `pgexec.ValidateSetting` refuses names that
  change the role, the claims or a limit.
- `confx.RequestSettings` (`request_settings.headers`,
  `request_settings.static`) with `ValidateRequestSettings` and
  `RequestSettings.FromRequest`: an allowlist copying request headers and
  fixed values into settings.
- `confx.Load` decodes `map[string]string` keys containing dots from
  environment variables and nested YAML as well as from quoted keys.
- `smarttags.Tags.Filterable` and `Sortable`: `@filterable` / `@sortable` or
  the V5 `+filterBy` / `+orderBy`, for the products' opt-in modes.
- `smartcomments/catalog.Index.ExactEnumName`: the V5 `@enumName` of an
  `@enum` table, the exact name of its enum type.
- `inflect.Input.ConstraintSchema` and `ConstraintTable`: the table
  `Constraint` is declared on. `Table` is the referenced table when a forward
  relation is named, so it cannot identify the constraint.

### Changed

- **Breaking:** `smartcomments/catalog.Index.Constraint` takes the
  constraint's table (`Constraint(schema, table, constraint)`) and
  `Index.Constraints` is keyed by `schema.table.constraint`. For a foreign key
  pass the referencing table.
- `pgexec.ApplyIdentity` and `RunTx` report a failed settings statement as
  `set identity: ...` (was `set claims: ...`), as `QueryTx` does.
- `smarttags`: the PostGraphile V5 token `@behavior -*` is a bare `@omit`: it
  hides the table, column, constraint or function, which used to be exposed
  with a warning. Later `+` tokens do not re-enable parts of the object
  (`-* +select` hides it too) and are logged as ignored.
- `smarttags.Tags.Check` no longer reports the V5 tokens `+filterBy` and
  `+orderBy` as unknown. A known positive token that an earlier `-*`,
  `-filterBy` or `-orderBy` cancels is reported with the new kind
  `OverriddenBehavior`.

### Fixed

- Smart comments on constraints that share a name across tables of one schema
  no longer overwrite each other, including `@omit` and the
  `|@fieldName` / `|@foreignFieldName` parts of identical `@foreignKey` values
  ([#98](https://github.com/suprbdev/pdbcore/issues/98)).

## [0.19.2] - 2026-12-19

### Changed

- CI and release workflows now use Go 1.27 (minimum module requirement in
  `go.mod` remains Go 1.26).

## [0.19.1] - 2026-11-24

### Added

- `confx.FlagHint` and `cliflags.Explain`: an unknown command-line flag that
  was a moved or removed config key is reported with the same "moved to" or
  "removed" hint as the key in a file (`unknown flag: --rls.enabled: moved to
  --roles.switch`). Install `Explain` with cobra's `SetFlagErrorFunc`.

## [0.19.0] - 2026-11-24

### Added

- SECURITY.md, CONTRIBUTING.md, CHANGELOG.md and a versioning, deprecation and
  supported-versions policy ([docs/compatibility.md](docs/compatibility.md)).
- Release artifacts are accompanied by a CycloneDX SBOM, a keyless cosign
  signature of the checksums and GitHub build provenance attestations.
- Compatibility policy: pdbcore stays v0.x and is the engine for pdbq and
  pdbr, with no external compatibility promise.
- A CI job builds and tests pdbq and pdbr at their `main` against the pull
  request.
- `smarttags`: `Omits` maps the PostGraphile V5 `@behavior` spellings
  `-filterBy` and `-orderBy` onto the `filter` and `order` actions; the old
  `-filter` and `-order` stay as deprecated aliases.
- `smarttags.Tags.Check` reports unknown `@omit` actions, unknown `@behavior`
  tokens and deprecated `@behavior` tokens against a product's
  `smarttags.Vocabulary`; `smartcomments/catalog.Check` runs it over every
  commented object of a catalog.

### Fixed

- `introspect.Introspect` no longer sorts the caller's schema slice in
  place (a live boot alphabetised the products' `schema.schemas`, which a
  cache boot did not); `Catalog.Schemas` keeps the configured order and
  `Hash` ignores it.
- Strict environment loading reports a variable that doubles the
  underscore after its section (`PDBQ_ROLES__ALLOWED`) with a did-you-mean
  hint instead of ignoring it.
- `confx.ValidateDatabase` rejects a negative `database.max_conns`, a
  non-positive `database.connect_timeout` and a negative
  `database.statement_timeout`; `ValidateIdentity` rejects a non-positive
  `auth.jwt.jwks_cache_ttl` with a JWKS URL (it silently became one hour);
  `ValidateWatch` and `watch.New` reject a non-positive poll interval (the
  polling fallback panicked).

### Breaking: API hygiene

See [docs/upgrading.md](docs/upgrading.md#api-hygiene).

- `confx.Load` takes `WithFlags(values)` instead of a pflag set;
  `confx/cliflags.Changed` replaces `confx.ChangedFlags`. `WithRemoved`
  names keys removed without a replacement. `MovedKeys`,
  `ParseTrustedProxy`, `ValidChannelName` and `TX.Mutations` are gone, and
  the shared doc tags no longer name a product.
- `pgexec.SanitizeMessage` is gone (use `Classify`); `ParseIsolation` and
  `ParseDetail` return an error instead of falling back.
- `contract.ParsePolicy`; `confx.Contract.Default` is a `contract.Policy`;
  `Contract.View` returns an error for an unknown policy; `Apply`,
  `OmitAll` and `TransformCatalog` are gone.
- `postgis.OutputSQL(ref, Output)`, `Derived.SQL(ref, f, Output)` and
  `RasterAccessor.SQL(ref, Output)` replace the json/jsonb × precision
  variants; `Ops()`, `Deriveds()`, `RasterAccessors()` and
  `contrib.VectorTypes()` replace the mutable variables; `Op.Index` and
  `Op.Arg` are `Op.Indexable` and `Op.OperandType`.
- `jwtmint.Sign`, `postgis.OpsDoc`, `OpNames` and `DerivedSuffixes` are
  gone.
- `watch.New(Config)` validates up front; `OnChange(ctx, cat)`; `Run` no
  longer writes into the watcher's configuration.

## [0.18.0] - 2026-11-23

### Breaking: identity and strict config

- `confx`: `rls` is replaced by `auth` / `roles` / `claims`; `ValidateIdentity`, `AuthConfig(Auth, Roles)`; `DefaultClaimsPrefix` = `jwt.claims`; optional `claims.json_setting`.
- `auth`: `New` returns `(*Authenticator, error)` and rejects unknown modes, jwt without a key source and headers mode without trusted proxies; typed `auth.Mode`; empty `AnonymousRole` → `ErrAuthRequired` (`auth.Challenge` for `WWW-Authenticate`); `SkipRoleSwitch` replaces `Enabled`; leeway and role claim paths.
- Strict `confx.Load`: unknown keys (file and prefixed env) are errors with moved-to / did-you-mean hints; generic typed `Plugins[S]` settings.
- `httpx`: `CORSPolicy{Origins, AllowMethods, ExposeHeaders}`; CORS appends to `Vary`.
- `pgexec`: SQLSTATE class 21 is user input; per-claim settings only with a non-empty prefix.

### Changes
* feat(auth)!: split auth, roles and claims config; strict config (#83)

## [0.17.0] - 2026-11-23

### Breaking: catalog format 10

- `GeneratedIdentity` is split into `GeneratedIdentityAlways` / `GeneratedIdentityByDefault`; `Column.Generated` is replaced by `GeneratedAlways()`, `OmittableOnInsert()` and `Identity()`.
- `Catalog.Hash()` no longer mutates the catalog and ignores the PostgreSQL minor version.
- Functions are ordered by schema, name and argument types, so overload keep-first is stable.
- `introspect/testdata/catalog_format.golden` fails the build if the JSON shape changes without a `CatalogFormatVersion` bump.
- Cache envelopes record their writer (`cache.Writer`); typed errors `*cache.FormatVersionError` and `cache.ErrCorrupt`.
- PostgreSQL < 14 is refused (`*introspect.UnsupportedServerError`, and in `pgexec.Connect`).

### Changes
* feat(introspect)!: catalog format 10 (identity kind, deterministic overloads, pure Hash) (#82)

## [0.16.0] - 2026-11-23

### Highlights

- **Extension-owned relations are skipped** (PostGIS `geometry_columns`, `geography_columns`, `raster_columns`, `raster_overviews`, `spatial_ref_sys`, …), like extension-owned functions.
- **Constraint columns**: `Index.ExpressionColumns` (columns used by key expressions and partial-index predicates), `Table.Checks`, and `Table.ConstraintReferences` / `ConstraintColumns` for integrity-error sanitizers.
- **Index operator classes**: `Index.OpClasses` / `OpClass(i)`, `contrib.IndexHint.Serves(method, opClass)`.
- **`NOT NULL … NOT VALID`** (PostgreSQL 18+): `Column.NotNull` requires a validated constraint; `ForeignKey.NotValid` / `MayDangle()`.
- **Headline bound**: `contrib.HeadlineDocumentSQL`, `MaxHeadlineDocument`, `HeadlineDocumentCost`.
- `CatalogFormatVersion` 9.

### Changes
* fix(introspect): skip extension-owned relations; record expression and predicate columns (#75)
* feat(introspect): NOT VALID constraints and index operator classes (#74)

## [0.15.0] - 2026-11-23

### Highlights

- **cube**: `contains` / `containedBy` / `overlaps`, `l2` / `l1` / `chebyshev` distances (ordering, scores) and GiST-served `<metric>DistanceLessThan` thresholds; JSON point/box codec.
- **earthdistance**: earth columns as `{lat, lon}`, `earthDistance` score in metres, `Expr.OrderSQL` (cube `<->` chord distance for KNN ordering and keyset cursors), `earthDistanceLessThan` with an `earth_box` prefilter; point `<@>` miles surface.
- **Raster**: `IsRaster`, header accessors (width, height, bands, SRID, pixel size, envelope), `RasterValueSQL` (`ST_Value` at a bound point and band), `RasterSummaryStatsSQL`, `RasterIntersectsSQL`; cost weights. "Raster and geometry do not have the same SRID" is classified as user input.

### Changes
* feat(contrib): cube and earthdistance; feat(postgis): raster columns (#70)

## [0.14.0] - 2026-11-23

### Highlights

- **GeoJSON precision**: `OutputPrecisionSQL` / `OutputJSONPrecisionSQL` render `ST_AsGeoJSON(ref, $n::int4)` with the digits bound (`CheckPrecision`: 0–15).
- **Buffer**: `BufferSQL` (`ST_Buffer(ref, $n::float8)`; metres on geography), `CheckBuffer`.
- **jsonb full-text search**: `jsonsearch` vocabulary gives json/jsonb columns the `matches*` operators and rank over `to_tsvector([config,] col)`.
- **Headlines**: `Op.HeadlineSQL` renders `ts_headline` with the match's own tsquery; `ParseHeadlineOptions` validates and bounds options, rendered as one bound parameter. Shared cost weights `HeadlineCost` (10) and `BufferCost` (5).

### Changes
* feat(postgis): GeoJSON precision; feat(contrib): jsonb full-text search and headlines (#69)

## [0.13.1] - 2026-11-23

### Security

- **Polymorphic resolution and hidden types.** `@anyelement` / `@anycompatible` tags could resolve to the row type of a contract-hidden or fully omitted table, keeping such functions inside a contract. Hidden relations are now recorded on the catalog (`Catalog.HideRelation` / `RelationHidden`, kept by `Clone`) and resolution refuses them; it also only resolves to built-in types or types the introspected catalog knows (non-introspected schemas are refused). No consumer changes needed.

### Changes
* fix(contract): polymorphic resolution never resolves to a hidden table type (#68)

## [0.13.0] - 2026-11-23

### Highlights

- **hstore**: `value` expression (`col -> key`, key bound) and `hasDefinedKey`.
- **ltree**: `parent`, `lca` (with a path; also on `ltree[]`) and `subpath` (`{offset, length?}`) accessors alongside `nlevel`.
- **fuzzystrmatch**: Levenshtein distance score, ordering and `levenshteinDistanceLessThan` threshold (computed with `levenshtein_less_equal`); `soundexEqualTo`, `metaphoneEqualTo`, `doubleMetaphoneEqualTo`.
- **intarray**: `matchesQueryInt` (`@@ query_int`, GIN/GiST index hints) and `icount`.
- New `Expr.Derived` flag, operand kinds `ArgTextDistance` / `ArgSubpath`, and an `Integer` coercion helper.

### Changes
* feat(contrib): hstore and ltree accessors, fuzzystrmatch, intarray (#66)

## [0.12.0] - 2026-11-23

### Changes
* feat(contrib): score expressions, pgvector threshold filters and bit distances (#65)

## [0.11.0] - 2026-11-23

### Highlights

- **pgvector** (`contrib.Vector`): `vector`, `halfvec`, `sparsevec`; distance expressions (`l2Distance`, `negativeInnerProduct`, `cosineDistance`, `l1Distance` on pgvector 0.7+), HNSW/IVFFlat index hints, `dims` / `norm` accessors, JSON-array codec.
- **unaccent** (`contrib.Unaccent`): `unaccentEqualTo`, `unaccentLike`, `unaccentIncludes`, `unaccentStartsWith` (two-argument `unaccent(regdictionary, …)`, safe when the extension schema is off the search_path).
- **PostGIS**: `bboxIntersects2D` (`&&` against a geometry); on geography columns `Perimeter` is now in metres and `Centroid` is spheroidal.

### Changes
* feat: pgvector and unaccent vocabularies, bboxIntersects2D, geography measures (#62)

## [0.10.0] - 2026-11-23

### Highlights

- **Polymorphic signatures**: `introspect` helpers parse SQL type spellings and rewrite polymorphic functions to concrete types; the smart-comments catalog hook applies `@anyelement <type>` / `@anycompatible <type>`. Fixture gains row-argument, row-array and polymorphic functions.
- **Watcher**: after installing its event trigger, `Run` waits (bounded by `Watcher.InstallWait`, default 30s) for transactions open at install time to end before the startup re-check, so DDL committed by them is no longer missed; `Ready` closes after that re-check.

### Changes
* fix(watch): wait for transactions open at trigger install before the startup re-check (#64)
* feat(functions): resolve polymorphic signatures; fixture functions with row and polymorphic args (#61)

## [0.9.0] - 2026-11-23

### Highlights

- **`pgexec.Savepoint`**: run a function inside a SAVEPOINT in a `RunTx` callback; a failure rolls back to the savepoint and returns `*RolledBackError` so the transaction continues. Serialization failures, deadlocks, `ErrRollback` and cancelled contexts still abort the transaction (and retry).

### Changes
* feat(pgexec): Savepoint helper for partial transaction recovery (#46)

## [0.8.1] - 2026-11-23

### Changes
* fix(pgexec): don't count a requested rollback as a database error (#44)

## [0.8.0] - 2026-11-23

### Highlights

- **Schema contracts**: named views of one catalog (e.g. `public`, `partner`, `internal`) that pdbq and pdbr each serve as a separate API. Membership comes from smart comments: `@contract a, b` and `@behavior +contract:x` / `-contract:x`, with a per-contract default policy (`include` / `exclude`). A contract only removes surface: hidden tables (with their partitions, foreign keys and row-typed functions), functions and foreign keys are dropped; hidden columns get a bare `@omit` so each product hides them everywhere.
- `introspect.Catalog.Clone()` (deep copy), `confx.Contract` config with validation, and per-contract metrics on a shared registry (`metrics.NewRegistry`, `RegisterPoolOn`).

### Changes
* feat(contracts): schema contract tags and catalog views (#42)

## [0.7.1] - 2026-11-23

### Changes
* fix(watch): catch DDL committed during startup; add Ready signal (#41)

## [0.7.0] - 2026-11-23

### Security

- **Claim spoofing in headers auth mode (fixed).** Claim headers such as `X-…-Claim-User-Id` and `X-…-Claim-User_id` (or case/separator variants) used to map to the same claim, and which value won was random per request, so a client behind a gateway could override a claim the gateway set. Each claim now has exactly one header spelling (`X-<prefix>-Claim-<Words-Joined-By-Hyphens>`); malformed, repeated or colliding claim headers are rejected with 401. New optional allowlist `rls.auth.header_claims`. Gateways must strip every client-supplied header with the claim prefix, in any letter case.
- **JWKS hardening.** Key fetches no longer serialize requests behind a global lock (forged tokens could stall every authenticated request for 10 s at a time); fetches are shared, run in the background with backoff on failure, stale keys keep verifying for one extra TTL during an IdP outage, and client errors no longer reveal the JWKS URL (it is logged server-side via `auth.Config.Logger`).

### Breaking changes

- Headers-mode requests with underscore, malformed, repeated or conflicting claim headers now get 401.
- `rls.auth.header_prefix`, `role_claim` and `header_claims` are validated as header-safe names in headers mode.

### Changes
* ci: run PG 14 and 19 on PRs, full matrix and docker on main (#34)
* ci: install postgresql-client only when psql is missing (#35)
* fix(auth): reject colliding claim headers and harden JWKS fetching (#39)

## [0.6.0] - 2026-11-23

### Changes
* feat(metrics): add Prometheus instrumentation, pgexec observer and confx metrics section (#32)
* feat(introspect): record domains as named types (#33)

## [0.5.0] - 2026-11-23

### Changes
* introspect: index catalog lookups, skip type-owned functions (#27)
* Add json output variants for postgis, hstore and range SQL (#29)

## [0.4.0] - 2026-11-23

### Security

**RLS bypass through role "none" (fixed).** Earlier versions accepted the role name `none` from a role claim (JWT or headers mode) when `rls.allowed_roles` was empty or listed it. PostgreSQL treats `SET ROLE none` as `RESET ROLE`, so such a request ran as the database connection's login role — often the table owner or a superuser — and row-level security did not apply. Role names `none`, `public` and `pg_*` are now rejected at config load (`rls.anonymous_role`, `rls.default_role`, `rls.allowed_roles`) and per request. Deployments should set `rls.allowed_roles` explicitly and should not connect as a superuser or table owner. The claims prefix is validated too (real GUC namespaces such as `plpgsql` or `pg_*` are refused).

### Highlights

- `pgexec.QueryTx`: RLS identity, claims and statements in one round trip (anonymous ~3x, 7 claims ~5x ops/s vs `RunTx` in benchmarks); `RunTx` claims now applied in one statement.
- watch: event triggers filter by watched schema (temp/other-schema DDL ignored), `OnChange` skipped when the catalog hash is unchanged, `Watcher.InitialHash`, sql_drop coverage, pinned `search_path`.
- PostGIS operand SQL is one value-independent expression per column type (stable prepared statements).
- `Column.BaseTypeSchema`; extension types matched by schema; custom range types (`Catalog.Ranges`) get contrib range vocabularies.
- `CatalogFormatVersion` 7 — regenerate schema caches.

### Changes
* Value-independent PostGIS operand SQL; base type schemas and range subtypes in the catalog (#25)
* pgexec: one-round-trip QueryTx for RLS; watch: filter DDL and skip unchanged catalogs (#26)

## [0.3.0] - 2026-11-22

### Changes
* Fix Singularize for words ending in sys/us/is and uncountables (#15)
* postgis: ParseFor column SRID, classify PostGIS input errors (#16)
* introspect: PostgreSQL 17-19 catalog support (temporal keys, NOT ENFORCED, virtual columns) (#17)
* Introspect function defaults/VARIADIC/OUT columns; skip partition clones (#21)
* contrib: operator vocabularies for full-text, trgm, hstore, ltree, citext, ranges, inet (#18)

## [0.2.0] - 2026-11-22

### Changes
* ci: test e2e against PostgreSQL 14-19 (#8)
* Introspect extensions and PostGIS column typmods (#9)
* postgis: connection-filter-postgis operator parity and more accessors (#10)

### New Contributors
* @archlemon made their first contribution in https://github.com/suprbdev/pdbcore/pull/8

## [0.1.0] - 2026-09-23

Initial release.

[Unreleased]: https://github.com/suprbdev/pdbcore/compare/v0.19.2...HEAD
[0.19.2]: https://github.com/suprbdev/pdbcore/compare/v0.19.1...v0.19.2
[0.19.1]: https://github.com/suprbdev/pdbcore/compare/v0.19.0...v0.19.1
[0.19.0]: https://github.com/suprbdev/pdbcore/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/suprbdev/pdbcore/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/suprbdev/pdbcore/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/suprbdev/pdbcore/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/suprbdev/pdbcore/compare/v0.14.0...v0.15.0
[0.14.0]: https://github.com/suprbdev/pdbcore/compare/v0.13.1...v0.14.0
[0.13.1]: https://github.com/suprbdev/pdbcore/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/suprbdev/pdbcore/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/suprbdev/pdbcore/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/suprbdev/pdbcore/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/suprbdev/pdbcore/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/suprbdev/pdbcore/compare/v0.8.1...v0.9.0
[0.8.1]: https://github.com/suprbdev/pdbcore/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/suprbdev/pdbcore/compare/v0.7.1...v0.8.0
[0.7.1]: https://github.com/suprbdev/pdbcore/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/suprbdev/pdbcore/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/suprbdev/pdbcore/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/suprbdev/pdbcore/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/suprbdev/pdbcore/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/suprbdev/pdbcore/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/suprbdev/pdbcore/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/suprbdev/pdbcore/releases/tag/v0.1.0
