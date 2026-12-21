# Releasing

Releases are cut by the maintainer, [@moutansos](https://github.com/moutansos), with the
[Release workflow](../.github/workflows/release.yml). Nobody edits version numbers by hand.

## One-time setup

1. **Environment:** in the repository settings, create an environment named `release`.
   Limit its deployment branches to `main`, and optionally require your approval, so
   publishing credentials are only exposed to release runs you approve.
2. **npm:** the `@moutansos` scope belongs to the npm user `moutansos`. Create a
   [granular access token](https://docs.npmjs.com/creating-and-viewing-access-tokens) with
   read and write access to the `@moutansos` scope (the package does not exist before the
   first release), and add it to the `release` environment as the secret `NPM_TOKEN`.
   Packages are published with [provenance](https://docs.npmjs.com/generating-provenance-statements).
3. **NuGet:** create an [API key](https://www.nuget.org/account/apikeys) with the
   *Push new packages and package versions* scope and the glob `Moutansos.Seaweedfs`, and
   add it as the secret `NUGET_API_KEY`. Consider reserving the `Moutansos.` ID prefix.

The workflow stops in its first job, before anything else runs, if either secret is
missing.

## Cutting a release

In GitHub, open **Actions > Release > Run workflow** on `main` and choose:

- **bump:** `patch`, `minor`, or `major`, applied to the latest final release. Before 1.0,
  use `minor` for breaking changes. Releases from v2 on need the Go SDK module path
  changed to `.../sdk/v2` first; the workflow refuses until then.
- **prerelease:** publish a release candidate, `X.Y.Z-rc.N`. It is a GitHub prerelease, is
  tagged `next` on npm, and is a prerelease on NuGet. Candidates do not move the baseline:
  after `0.2.0-rc.1`, a `minor` release is `0.2.0`.

Cut the first release as a candidate (`minor` with **prerelease**, giving `0.1.0-rc.1`), then
promote it with `minor` once it is verified.

## What the workflow does

1. **preflight:** requires `main` and the registry secrets.
2. **prepare:** computes the version from the `v*` tags (`scripts/version.py`), writes it
   everywhere it is recorded, regenerates the schema and SDKs, and commits and tags
   locally. With that commit it runs lint, the license check, unit tests, the codegen
   check, the lifecycle tests, and every example against freshly built SDK packages. It then
   builds the plugin archives for Linux, macOS, and Windows on amd64 and arm64
   (`make dist`), and checks that the Pulumi CLI installs the plugin from them.
3. **tag:** pushes exactly the tested commit to `main` with the tags `vX.Y.Z` and
   `sdk/vX.Y.Z` (the Go SDK module), in one atomic push that fails if `main` moved since
   the run started. Nothing is pushed if any check failed.
4. **github-release:** creates the GitHub release with the archives, `checksums.txt`,
   `schema.json`, install instructions, and generated notes.
5. **verify-plugin:** on a clean machine, the Pulumi CLI installs the plugin from the
   GitHub release by itself.
6. **publish-npm** and **publish-nuget:** publish the packages built and tested in step 2.
7. **verify-published:** waits until npm and NuGet serve the version, then runs the
   examples in clean projects against the published SDKs and the Go module tag, with no
   plugin cached.

## When something fails

- **Before `tag`:** nothing was pushed or published. Fix the problem on `main` and run the
  workflow again; it computes the same version.
- **After `tag`:** the version is taken. Use **Re-run failed jobs**. Publishing skips
  versions that are already published. Creating the GitHub release fails if it exists; if
  it was created only partly, delete it (not the tag) and rerun.
- **A bad release:** publish a fixed patch release. Deprecate the bad version on npm
  (`npm deprecate @moutansos/pulumi-seaweedfs@X.Y.Z "<reason>"`) and unlist it on NuGet.
  Never move or delete a pushed tag: the Go module proxy and users have already seen it.

## Not automated yet

- Publishing the Python SDK to PyPI: [#5](https://github.com/moutansos/pulumi-seaweedfs/issues/5)
- Publishing the Java SDK to Maven Central: [#6](https://github.com/moutansos/pulumi-seaweedfs/issues/6)
- Listing the provider in the Pulumi Registry, which Pulumi HCL needs to resolve
  `pulumi/moutansos/seaweedfs`: [#7](https://github.com/moutansos/pulumi-seaweedfs/issues/7)

Both SDKs are already built and tested by every release.
