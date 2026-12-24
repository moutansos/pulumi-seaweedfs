# Releasing

Releases are cut by the maintainer, [@moutansos](https://github.com/moutansos), with the
[Release workflow](../.github/workflows/release.yml). Nobody edits version numbers by hand.

## One-time setup

The workflow stores no registry credentials. npm and NuGet trust its GitHub identity
([trusted publishing](https://docs.npmjs.com/trusted-publishers)) and issue short-lived
credentials to the publishing jobs only.

1. **Environment:** in the repository settings, create an environment named `release` and
   limit its deployment branches to `main`. The publishing jobs run in it, and the
   registries trust only that environment. Required reviewers are not needed, since only
   people with write access can start the workflow. If you add them anyway, GitHub asks for
   approval when publishing starts, after the tag and the GitHub release exist: approve it
   promptly. A rejection or timeout leaves a version without packages; use **Re-run failed
   jobs** to publish it.
2. **NuGet:** on nuget.org, open your user name > **Trusted Publishing** and add a policy:
   owner `moutansos`, repository `pulumi-seaweedfs`, workflow file `release.yml`,
   environment `release`, with the scope that allows pushing new packages and versions and
   the glob `Moutansos.Seaweedfs`. A policy that has not been used yet may show as
   temporarily active for 7 days; the first release makes it permanent. Then add a
   repository *variable* (not a secret) named `NUGET_USER` holding your nuget.org user
   name (your profile name, not your email). Consider reserving the `Moutansos.` ID prefix.
3. **npm:** npm can only trust a workflow for a package that already exists, so the first
   version is published by hand, once:
   1. Enable two-factor authentication on the npm account `moutansos`, which owns the
      `@moutansos` scope.
   2. Run the first release. Its **publish-npm** job fails and prints the two commands
      that download the tested package from the run and publish it.
   3. Wait until `npm view @moutansos/pulumi-seaweedfs@X.Y.Z-rc.N` finds the version; npm
      takes a few minutes to process a new package. Then re-run the failed jobs of the
      first release. Publishing to npm is skipped because the version exists, and the
      published packages are verified.
   4. **Just before the second release** (for example, when promoting the first release
      candidate), open the package's **Settings > Trusted Publisher** on npmjs.com, choose
      GitHub Actions, and enter repository owner `moutansos`, repository
      `pulumi-seaweedfs`, workflow `release.yml`, and environment `release`. Allow
      `npm publish`. A new trusted publisher expires unless a publish through it succeeds
      within two days, and step 3 does not count, because it publishes nothing. So run the
      second release right away. If the configuration expired, delete it, add it again,
      and re-run the failed jobs.

   From then on, every release publishes to npm by itself, with
   [provenance](https://docs.npmjs.com/generating-provenance-statements). Consider
   setting the package's publishing access to *Require two-factor authentication and
   disallow tokens* afterwards; trusted publishing keeps working.

The workflow stops in its first job if `NUGET_USER` is missing, and warns if the npm
package does not exist yet.

## Cutting a release

In GitHub, open **Actions > Release > Run workflow** on `main` and choose:

- **bump:** `patch`, `minor`, or `major`, applied to the latest final release. Before 1.0,
  use `minor` for breaking changes. Releases from v2 on need the Go SDK module path
  changed to `.../sdk/v2` first (in the schema's Go options and `sdk/go.mod`); the
  workflow refuses until then.
- **prerelease:** publish a release candidate, `X.Y.Z-rc.N`. It is a GitHub prerelease, is
  tagged `next` on npm, and is a prerelease on NuGet (install it with `--prerelease`, or
  with an explicit `--version`). Candidates do not move the baseline:
  after `0.2.0-rc.1`, a `minor` release is `0.2.0`.

Cut the first release as a candidate (`minor` with **prerelease**, giving `0.1.0-rc.1`), then
promote it with `minor` once it is verified.

## What the workflow does

1. **preflight:** requires `main` and the NuGet user name.
2. **prepare:** computes the version from the `v*` tags (`scripts/version.py`), writes it
   everywhere it is recorded, regenerates the schema and SDKs, and commits and tags
   locally. With that commit it runs lint, the license check, unit tests, the codegen
   check, the lifecycle tests, and every example against freshly built SDK packages. It then
   builds the plugin archives for Linux, macOS, and Windows on amd64 and arm64
   (`make dist`), and checks that the Pulumi CLI installs the plugin from them.
3. **tag:** pushes the tags `vX.Y.Z` and `sdk/vX.Y.Z` (the Go SDK module), which point at
   exactly the tested commit, in one atomic push. Nothing is pushed if any check failed.
   The commit is not pushed to `main` (see [Versions on main](#versions-on-main)).
4. **github-release:** creates the GitHub release with the archives, `checksums.txt`,
   `schema.json`, install instructions, and generated notes.
5. **verify-plugin:** on a clean machine, the Pulumi CLI installs the plugin from the
   GitHub release by itself.
6. **publish-npm** and **publish-nuget:** publish the packages built and tested in step 2.
7. **verify-published:** waits until npm and NuGet serve the version, then runs the
   examples in clean projects against the published SDKs and the Go module tag, with no
   plugin cached.

## Versions on main

`main` accepts changes only through pull requests with passing checks, and that includes
the release workflow. The release commit, which sets the version, therefore sits on top of
the `main` commit it was started from and is reachable only from its tags. GitHub notes on
its page that it belongs to no branch; that is expected. npm's provenance names the `main`
commit the run started from, not the tagged release commit.

The versions recorded on `main` (`Makefile`, the schema, the SDKs, the examples' pins, and
the Registry page `docs/_index.md`) stay behind the latest release. Releases do not depend
on them: the workflow computes the next version from the tags. To bring `main` up to date,
for example so its examples pin the latest release, open a pull request with the result of:

```sh
python3 scripts/version.py set X.Y.Z && make codegen
```

## When something fails

- **Before `tag`:** nothing was pushed or published. Fix the problem on `main` and start a
  new run; it computes the same version. **Re-run failed jobs** also works, for
  example after a flaky test; it releases the `main` commit the run started from,
  and refuses if a later release was cut from a newer commit.
- **After `tag`:** the version is taken. Use **Re-run failed jobs**, which GitHub allows
  for 30 days after the run. Every job after `tag` is safe to rerun: publishing skips
  versions that are already published, and the GitHub release job uploads any missing
  assets to an existing release. Do not use **Re-run all jobs** for a run that pushed its
  tags: **prepare** refuses, because the tags name the run that made them. After that,
  **Re-run failed jobs** only repeats the refusal, so if publishing was unfinished,
  download the tested files with `gh run download <run id> --name release` and finish the
  remaining steps by hand.
- **A bad release:** publish a fixed patch release. Deprecate the bad version on npm
  (`npm deprecate @moutansos/pulumi-seaweedfs@X.Y.Z "<reason>"`) and unlist it on NuGet.
  Never move or delete a pushed tag: the Go module proxy and users have already seen it.

## Not automated yet

- Publishing the Python SDK to PyPI: [#5](https://github.com/moutansos/pulumi-seaweedfs/issues/5)
- Publishing the Java SDK to Maven Central: [#6](https://github.com/moutansos/pulumi-seaweedfs/issues/6)
- Listing the provider in the Pulumi Registry, which `pulumi package add
  moutansos/seaweedfs` needs, and with it Pulumi HCL: [#7](https://github.com/moutansos/pulumi-seaweedfs/issues/7)

Both SDKs are already built and tested by every release.
