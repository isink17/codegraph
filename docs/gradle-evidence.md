# Kotlin Gradle evidence artifact

This contract defines an explicitly produced artifact for one selected Kotlin
Gradle compilation. It is not a Gradle invocation path for ordinary indexing.

## Invocation and scope

The producer runs only after an explicit user action naming one repository,
build root, Gradle project path, and Kotlin compilation. It may inspect Gradle's
resolved model for that compilation and execute the user's requested Gradle
tasks. That execution boundary must be visible in the command and output. The
artifact importer performs no process execution. `index`, `update`, `watch`,
`serve` startup/autosync, and MCP indexing never invoke the producer or a build.

This contract covers Kotlin Gradle only. It does not define Maven support,
whole-repository completeness, or automatic compilation selection.

## Versioned artifact

`internal/buildevidence.Artifact` uses schema
`codegraph.gradle_kotlin_evidence/v2`. It identifies producer name/version,
opaque repository identity and canonical root marker, repository-relative build
root, selected Gradle project and Kotlin compilation, and observable Gradle,
Kotlin plugin/compiler, Gradle runtime JDK, and selected Kotlin toolchain
version configuration. Tool values may be absent only when the corresponding
identity dimension is incomplete or unknown. Runtime and selected toolchain
configuration remain separate; neither version string identifies JDK contents.

The artifact carries one SHA-256 input fingerprint. The producer computes it
deterministically from all relevant inputs used for this selected compilation:
settings/build scripts and wrapper configuration; selected Gradle model and
source-set identity; source contents; generated/excluded roots and their
selection inputs; dependency graph and available metadata; and compiler/tool
identity. Unknown inputs and their states are part of the fingerprint. A
timestamp is never a freshness key. An importer must compare against a
fingerprint recomputed for current inputs and refuse a mismatch as stale.

The six v1 evidence dimensions are independent: `source`, `generated`, `excluded`,
`dependency`, `external_metadata`, and `compiler_identity`. Each records
`complete`, `incomplete`, or `unknown` plus provenance. Producer execution does
not promote a dimension. Complete source/generated/excluded evidence means the
selected compilation's roots were enumerated, including a proven empty set.
Complete dimensions must carry their corresponding payload explicitly; an
empty set is encoded as `[]`, while missing or `null` payloads are refused.
Excluded roots are emitted only when the build model proves them. Dependency
observations use `positive`, `negative`, `unknown`, or `ambiguous`; an
incomplete or unknown dependency scope cannot support a negative fact. Missing dimensions normalize
to explicit `unknown` with `dimension omitted from artifact` provenance.

Roots use normalized repository-relative slash paths. Dependency and external
metadata facts include their evidence provenance and stable identity; external
metadata includes a content SHA-256. The validator rejects absolute or escaping
root paths, malformed fingerprints, unsupported states, missing identity, and
unknown JSON fields. Before marking roots complete, the producer resolves
symlinks and verifies the selected root remains under the repository; an
escaping or unprovable symlink makes that dimension incomplete or unknown, and
absolute machine paths are not persisted. JSON input is bounded to 16 MiB.

## Security and freshness

The artifact has no arbitrary environment-variable map, command-line capture,
credentials, or build logs. Tool identity is an allowlisted set of version
strings. Repository identity must be opaque and must not embed credentials.
Build root and source roots are relative to the repository identity. Exporters
must not serialize environment values merely because Gradle can expose them.
Free-form producer, identity, and provenance fields must use controlled
non-secret values; the schema has no field for credentials or environment
values.

Evidence is usable only when schema, repository/build/compilation identity, and
current input fingerprint match. Otherwise the artifact is rejected or all
affected dimensions remain unknown; timestamp-only acceptance is forbidden.
Import validation is read-only and does not write scope evidence to SQLite.
The classifier remains disabled.

## Current producer

`codegraph export-gradle-evidence` explicitly runs the executable supplied with
`--gradle` for one selected Kotlin/JVM project and compilation. It resolves that
compilation's Gradle classpath and records positive module coordinates plus the
Kotlin source-set roots. It never discovers or launches a project wrapper
implicitly. The integration fixture pins Kotlin Gradle Plugin 2.3.20 and asserts
Gradle 9.3.1.

The v2 producer records the selected Kotlin compile task path and configured
compiler version, then makes the evidence task depend on that selected compile
task. It disables Gradle build-cache reuse, observes the selected task through a
Gradle task listener, hashes bounded declared task inputs and declared `.class`
outputs both immediately before and after the selected task, and records whether
the input hashes stayed stable. It records repository-relative output roots and
class hashes, and does not clean or overwrite existing build outputs. The
producer records whether the declared output roots were empty before the task;
nonempty roots remain untouched and keep output trust incomplete. The pinned
fixture verifies
Gradle 9.3.1, `:app:compileKotlin`, and Kotlin 2.3.20. `TASK_REPORTED_WORK`
means only Gradle reported work for that task. `UP_TO_DATE`, `FROM_CACHE`,
`NO_SOURCE`, skipped, and no-work outcomes retain their observations without
promoting execution or output trust. Raw skip text and machine paths are not
serialized.

For ordinary exports without the opt-in compiler probe, Gradle's project/task
history is kept in a per-repository CodeGraph directory under the user's cache
directory so repeat explicit exports can report `UP_TO_DATE`; this is distinct
from Gradle build-cache reuse, which remains disabled. The cache contains
Gradle's local project state, not evidence or a compiler cache attestation.

The producer deliberately reports source and dependency dimensions as
`incomplete`; generated/excluded roots and external metadata as `unknown`; and
compiler identity as `incomplete`. The v2 tool fields explicitly call out the
Gradle runtime JDK. Selected Kotlin toolchain and compiler runtime remain
unknown. Compiler artifact candidates are task-input file names and byte hashes;
they do not prove which artifacts were loaded. The v2 proof dimensions for task
execution, ABI input closure, and output provenance remain `incomplete`, even
when the task reported work and output hashes exist: clean output state,
generated/excluded inputs, full compiler/plugin/options/toolchain closure, and
external dependency freshness are not established. `CurrentFingerprint`
covers the local repository file tree and reported source roots; v2 also checks
each listed class output against its recorded hash. It cannot
revalidate external dependency artifacts or environment-driven Gradle model
changes. The artifact is not imported into Store, and the classifier remains
disabled.

The decoder continues to accept `codegraph.gradle_kotlin_evidence/v1` as its
original diagnostic format. V1 artifacts cannot contain the v2 proof section,
and v1 evidence is never promoted based on fields added in v2. Re-export is
required to obtain v2 observations; even v2 does not authorize resolver
bindings while its required trust dimensions are incomplete or unknown.

The artifact contains no arbitrary environment variables, credentials, build
logs, or absolute machine paths. Source roots are canonical repository-relative
paths, and escaping symlinks fail closed. The output must be outside the
repository and is never overwritten. Ordinary index/update/watch/serve/MCP
paths do not call the producer.

## Opt-in Kotlin task classpath snapshot

`export-gradle-evidence --dependency-snapshot` writes a separate
`<output>.classpath.json` sidecar using schema
`codegraph.kotlin_task_classpath_snapshot/v1`. The v2 artifact contract and
fingerprint remain unchanged. The sidecar identifies the same repository,
project, Kotlin compilation, exact compile task, and v2 input fingerprint.

The observation source is the selected KGP task's public
`KotlinCompile.libraries` Gradle `FileCollection`. The exporter records its
Gradle `asPath` rendering order and checks its members against the FileCollection.
For the pinned fixture, that task collection matched the selected compilation's
`compileClasspath` file collection. This records the selected task's declared
classpath files. It does not prove that the compiler consumed every entry or
establish complete compiler input closure. The names in the sidecar are
`RESOLVED_TASK_CLASSPATH_CONTENT_SNAPSHOT` (observable task files) and
`COMPILER_CONSUMED_CLASSPATH_COMPLETE` (always `unknown` here).

Each observable entry preserves its position and duplicate record, uses a
repository-relative or Gradle-user-home-relative locator, and hashes file bytes
or a deterministic directory listing of relative file paths, sizes, and file
SHA-256 values. Entry roles identify matched external JARs, project outputs,
local files, directories, or an unknown role. Component coordinates are
metadata only; they never substitute for byte identity. When Gradle exposes a
transformed output through `KotlinCompile.libraries`, the bytes at that actual
observed path are hashed. The sidecar does not claim that a transformation
occurred unless the available component/file mapping proves the identity.
In the pinned Gradle 9.3.1 / KGP 2.3.20 fixture, a `files(...)` dependency is
present in `KotlinCompile.libraries` and its bytes are hashed, but the resolved
artifact mapping supplies no component identity for that path. It therefore
stays role `unknown` with incomplete provenance. Unclassified provenance
remains incomplete even if the observed bytes hash.

The producer bounds classpath entry count (10,000), directory file count
(50,000), total bytes (1 GiB), and individual files (256 MiB). Unsupported
locations, missing/unreadable files, symlinks, unstable content, and exceeded
limits produce explicit incomplete entries. No truncated snapshot is marked
complete. Files outside the repository and Gradle user home are not recorded by
absolute path. Hashing and read-only validation use Go root-scoped filesystem
handles anchored to the canonical repository or Gradle home, so a parent
symlink swap cannot redirect an opened file outside that root. Detected file or
directory replacement during hashing is incomplete; the snapshot is not a
defense against a malicious same-user process that can mutate and restore file
contents and metadata between observations. Publication preflights the primary artifact and all requested
sidecars, publishes the primary first, and reports a later partial sidecar
failure without overwriting existing files.

`validate-gradle-dependency-snapshot --repo-root PATH --evidence FILE
--snapshot FILE [--gradle-user-home PATH]` is read-only and invokes no Gradle.
It verifies that the sidecar belongs to the supplied v2 artifact, recomputes
the current v2 local fingerprint, and rehashes every previously recorded path.
One aggregate budget covers that fingerprint, selected output checks, and
classpath entry revalidation: 2 GiB of file bytes read, 110,000 file-hash
operations, and 110,000 directory-entry visits, in addition to the per-file,
per-directory, and classpath-entry limits. A directory's content pass hashes
each file twice, so that work counts twice. The scan observes context
cancellation between directory entries and during file reads.
Repeated entries with the same scope, relative path, and kind reuse one
verified observation while remaining duplicated and ordered in the sidecar.
If an aggregate budget is exhausted, build-evidence freshness or affected and
subsequent unverified classpath entries stay incomplete; validation cannot
report complete byte freshness.
`recorded_content_freshness=complete` means those recorded paths still have the
same bytes. The validator does not enumerate today's Kotlin task classpath,
re-resolve Gradle, or detect a newly selected dependency that was not in the
old snapshot. Therefore `dependency_selection_freshness` and compiler-consumed
completeness remain `unknown`; a fresh byte check is not proof that the resolved
dependency selection is still current.

A Gradle compile task may be `UP_TO_DATE` after a dependency JAR's non-ABI bytes
change because Gradle/KGP may normalize classpath inputs by ABI. The sidecar
still records and validates the bytes at the task's declared classpath paths,
while the existing v2 output-provenance state remains incomplete for the
up-to-date task. This observation makes no ABI or semantic-change claim.

The sidecar has no compiler, resolver, importer, Store classifier, or JVM ABI
consumer. The existing v2 `dependency` dimension remains incomplete, and no
trust state is promoted from a successful export or hash.

`ValidateSemanticResolutionBundle` is a preparatory validation gate for a future
explicit consumer. It binds compiler, source, and classpath observations to one
artifact and current fingerprint, but has no caller in the resolver or Store;
matching metadata never promotes diagnostic evidence to trusted JVM identity.
The current compiler probe lacks independently authenticated repository/build
provenance, so this gate deliberately rejects otherwise matching complete
compiler bundles until that proof exists.

## Opt-in Kotlin task source snapshot

`export-gradle-evidence --source-snapshot` writes a separate
`<output>.sources.json` sidecar with schema
`codegraph.kotlin_task_source_snapshot/v1`. It preserves the v2 artifact and
fingerprint semantics. This first implementation supports Gradle 9.3.1 with
Kotlin Gradle Plugin 2.3.20 and one selected Kotlin/JVM compilation.

The selected Kotlin file membership comes from the public KGP
`KotlinCompileTool.sources` FileCollection, observed immediately before and
after the selected compile task using a Gradle task execution listener. The
source file collection is lazy and includes KGP source extension and
include/exclude pattern filtering. This is declared selected-task membership;
it is not a proof of compiler-consumed files. Java and script inputs handled
separately by KGP are outside this Kotlin-source sidecar.

For explanation, the exporter records KotlinSourceSet.allKotlinSources
candidates and experimental KotlinSourceSet.generatedKotlin membership.
Generated-set membership may label an entry as registered-generated-set, but
producer task ownership remains unknown. The exporter does not infer generated
origin from paths or names. Exclusion coverage is incomplete: arbitrary
Gradle predicates are not enumerable, and the finite source-set candidate list
does not establish every file considered or rejected by the build.

Selected source bytes are SHA-256 hashed through the existing rooted,
bounded filesystem reader. Paths outside the repository, symlinks, missing or
unstable files, and budget exhaustion fail closed. The sidecar has explicit
membership, recorded-byte, candidate, generated-set, exclusion, generated
ownership, and compiler-consumption states. The last three trust boundaries
remain incomplete/unknown as appropriate and never promote resolver evidence.

`validate-gradle-source-snapshot --repo-root PATH --evidence FILE --snapshot
FILE` is read-only and never invokes Gradle. It checks the related v2
fingerprint and rehashes only recorded source paths. Therefore its recorded
byte freshness does not prove current task membership: newly selected paths
and today's Gradle filters remain unknown. Compiler-consumed source
completeness and generated producer ownership also remain unknown.

Directory symlinks in the scanned repository currently refuse fingerprinting.
The output parent must already exist; its canonical path is checked before
Gradle starts, including symlinked parents.

`internal/buildevidence.Decode` validates bounded JSON and normalizes omitted
dimensions to unknown. `Artifact.ValidateCurrent` refuses a changed fingerprint;
`CurrentFingerprint` recomputes the local file inputs above. These checks do not
attest omitted Gradle inputs or promote incomplete evidence to complete.
Local fingerprint records use length framing and per-file content hashes. Artifacts
created with the earlier delimiter-only fingerprint must be explicitly re-exported;
their old fingerprints fail the current freshness check.

## Optional compiler callback probe

The exporter also accepts `--compiler-probe-jar <path>` as an explicit
diagnostic opt-in. This writes `<output>.compiler-probe.json` using the
separately versioned `codegraph.kotlin_compiler_probe/v2` schema; the v2
build-evidence artifact remains unchanged. The supplied probe must be built from
`internal/buildevidence/compilerprobe` against `kotlin-compiler-embeddable`
2.3.20. The JAR is external to the target repository, bounded to 64 MiB, and
hashed before Gradle starts. Its manifest must identify probe version 2.0.0,
protocol 2, and Kotlin compiler 2.3.20. The plugin reports its own JAR hash,
which must match that supplied identity.

For this pinned integration only, the generated init script finds the exact
Kotlin compile task for the selected project/compilation and adds
`-Xplugin` plus bounded plugin options to that task's public
`KotlinCompile.compilerOptions.freeCompilerArgs` API. The exporter creates a
cryptographically random 256-bit token for each invocation and a fresh
private record location. The Kotlin compiler's `CompilerPluginRegistrar`
callback reads and echoes that token, selected project/compilation/task, and
probe identity. Exporter validation requires exact equality and links the
separate record to the v2 input fingerprint. It does not consume a callback
from another task or invocation. No process-global token state is used.

The fresh token is passed in `KotlinCompile.compilerOptions.freeCompilerArgs`,
which Gradle treats as a selected-task input. Consequently, repeated opt-in
exports with distinct tokens force that task to run again even when source and
toolchain inputs are otherwise unchanged; this differs from an ordinary
no-probe repeat, which can be `UP_TO_DATE`. The pinned fixture verifies that a
second opt-in export has a distinct token, runs the selected task, and receives
a fresh callback. If Gradle reports a skipped task for another reason, the
exporter records `UNKNOWN` rather than reusing an observation. The pinned
same-token lifecycle experiment separately reproduced `UP_TO_DATE` with no new
callback; fail-closed unit coverage also exercises skipped outcomes.

`--compiler-execution-strategy daemon` and `in-process` optionally select the
matching KGP 2.3.20 execution strategy for controlled experiments. Omitting it
leaves the build's configured default intact. Other strategies and KGP
versions are unsupported by this probe. Unsupported or incomplete class
identity, missing callback, skipped task, or unavailable CodeSource is
`UNKNOWN`; malformed, duplicate, mismatched, or oversized records are rejected.
The exporter does not infer a callback from Gradle success. The plugin record
is bounded, written to a fresh private directory through a temporary file and
atomic no-replace publication, and contains no full command line, environment,
credentials, or absolute machine paths. A same-user build script can forge a
local record; this is a diagnostic for an explicitly authorized local build,
not protection against a malicious build.

The strongest status is `CORRELATED_COMPILER_CLASS_OBSERVATION`. It records
the `K2JVMCompiler` class name, classloader type, CodeSource artifact filename
and SHA-256 when available, class-resource SHA-256, process ID/start time, and
runtime version. Protocol v2 also records the callback JVM's vendor and the
selected task's Kotlin toolchain Java version when the public
`kotlinJavaToolchain.javaVersion` provider exposes it. These are separate
observations: the toolchain version does not identify its vendor or installation,
and no API in this probe proves that the selected toolchain is the compiler JVM.
Same-version JDK installations therefore remain indistinguishable. These are
observations made during a compiler callback.
CodeSource and class-resource hashes do not prove post-transformation bytes
defined by the JVM, all compiler/plugin classes in that process, or output
attribution. They are not a full loaded-bytecode attestation and never mean
`COMPILER_TRUST_COMPLETE`. No resolver, classifier, or ABI-family behavior
consumes this diagnostic record. Old v1/v2 artifacts retain their original
meaning.

Build the optional JAR with a cached Gradle 9.3.1 executable and an external
build directory, for example:

```sh
gradle --no-daemon --project-cache-dir /tmp/cg35-gradle-cache \
  -PprobeBuildDir=/tmp/cg35-probe-build \
  -p internal/buildevidence/compilerprobe jar
codegraph export-gradle-evidence ... \
  --compiler-probe-jar /tmp/cg35-probe-build/libs/codegraph-kotlin-compiler-probe-2.0.0-kotlin-2.3.20.jar
```

## Stored JVM type evidence

Independently of this artifact, the index stores JVM source facts (migrations
006 and 007): Java and Kotlin type declarations, callable parameter and result
positions, modifiers, generic and value-class syntax, and Kotlin typealias
target spellings, plus six per-repository compilation-scope dimensions with
the same names and states as above. Every dimension starts and stays `unknown`,
because nothing imports build evidence. Type-dependency observations are
recorded only when scope is complete, so in practice none are.

These facts describe source syntax, not canonical JVM identity. No resolver
consumes them to bind a call. Kotlin calls whose JVM name or descriptor depends
on the compilation (value and inline classes, typealiases from dependencies,
mangled names) stay unresolved: a repository's source alone cannot prove which
JVM method such a call reaches.
