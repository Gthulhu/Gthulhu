# Releasing Gthulhu

Gthulhu uses [Semantic Versioning](https://semver.org/). One version `X.Y.Z` covers the whole
repository: the Git tag `vX.Y.Z`, the binaries, the container images and the Helm chart. Releases
continue the published 1.x line. [qumun](https://github.com/Gthulhu/qumun) has its own versions, and
each Gthulhu release pins one qumun commit as a submodule.

## What each number means

| Bump | When | Pull request title |
|---|---|---|
| Major | A user must change something to upgrade: a stable interface (below) is removed, renamed or changes meaning | `feat!: ...`, `fix(api)!: ...` |
| Minor | New behavior that existing setups can ignore, a deprecation, or a breaking change to an experimental interface | `feat: ...`, `feat(scheduler): ...` |
| Patch | Everything else: fixes, dependencies, docs, CI, refactoring | `fix: ...`, `chore: ...`, `docs: ...` |

**Stable interfaces:** the Manager and Decision Maker REST APIs (`/api/v1`), configuration file keys
and command-line flags, Helm values, and the meaning of scheduling priorities.

**Experimental interfaces:** `v1alpha1` CRDs, DRA selectors in node policies, and Claim2Core
(`DRAExecutionPolicy`, execution plans and the runtime controller), including their REST fields and
endpoints. These may break in a minor release. Don't use
`!` for them; write `feat: ...`, describe the upgrade step in the pull request, and add it to the
release notes. The Go packages in this repository are not a public API.

Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/), because the
next version and the release notes are built from them. **Squash and merge** keeps the title as the
commit subject. A title without a type counts as a patch, and the dry run lists it for a manual check.

## Cut a release

1. **Dry run.** Open [Actions → Release](https://github.com/Gthulhu/Gthulhu/actions/workflows/release.yaml),
   choose **Run workflow** on `main` and leave **Dry run** ticked. The run summary shows the next version,
   why it was chosen, and the notes. Nothing is created.
2. **Check the version.** Look at the titles listed as having no type. If the version is wrong, choose
   `patch`, `minor` or `major` instead of `auto` in the next step.
3. **Create the draft.** Run the workflow again with **Dry run** unticked. It requires passing Go and CI
   runs on that commit, then creates a draft release with the Helm chart attached. There is still no tag.
4. **Publish.** Open the draft under [Releases](https://github.com/Gthulhu/Gthulhu/releases), edit the notes
   (add upgrade steps for breaking or experimental changes), and select **Publish release**. This creates
   the tag, which starts the Go and CI workflows that build and push the images.
5. **Verify.** Wait for both workflows to pass on the tag, then check the images and the chart:

   ```bash
   docker run --rm --entrypoint /gthulhu/main ghcr.io/gthulhu/gthulhu:X.Y.Z version
   ```

   ```bash
   helm template gthulhu https://github.com/Gthulhu/Gthulhu/releases/download/vX.Y.Z/gthulhu-X.Y.Z.tgz | grep image:
   ```

To drop a draft, delete it; nothing else needs undoing. Never move or reuse a published tag: release a
new patch version instead. If a tag's workflow fails for an unrelated reason, re-run it.

The images are pushed after the tag's tests pass, so the chart's images don't exist until then.

## Try it locally

These commands only read Git history (packaging the chart also needs Helm):

```bash
scripts/release.sh version
```

```bash
scripts/release.sh notes
```

```bash
scripts/release.sh chart 1.5.0 /tmp/chart
```

## Where the version comes from

| Artifact | Version |
|---|---|
| Images `gthulhu`, `gthulhu-scx`, `gthulhu-api` | Tags `X.Y.Z`, `X.Y` and `X` from the Git tag |
| `main version`, `/version` on both API servers | Build argument `GTHULHU_VERSION`: `X.Y.Z` for a release, the branch name for a branch image |
| Local `make build` and `make cli` | `git describe` |
| Helm chart | `version`, `appVersion` and the Gthulhu image tags are stamped when the chart is packaged; the values in the repository are placeholders |

The `latest` image tag also moves with every push to `main`, so pin `X.Y.Z` in production.
