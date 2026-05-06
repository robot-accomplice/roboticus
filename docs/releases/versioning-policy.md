# Release Versioning Policy

Status: normative.

Roboticus follows Semantic Versioning for public release tags and installer-visible
versions.

## Version Meaning

- `MAJOR` changes when compatibility or operating assumptions break.
- `MINOR` changes when a release adds a planned feature set or materially expands
  product capability while preserving compatibility.
- `PATCH` changes when a release corrects defects, release artifacts, installer
  drift, documentation defects tied to a shipped release, or other hotfix-class
  behavior without expanding the planned feature surface.

## Release-Line Rules

- Feature slates must not consume patch numbers merely because they are next in
  sequence. A planned feature release after `1.0.x` is `1.1.0`.
- Hotfixes against `1.0.8` consume the `1.0.x` patch line, starting with
  `1.0.9`.
- The former `1.0.9` feature slate is now the `1.1.0` feature slate.
- Build metadata versions such as `1.0.8+hotfix.1` are not used for normal
  public installer releases because installers, registries, and GitHub latest
  semantics need one monotonically advancing public version.
- Do not invent a fourth numeric segment such as `1.0.8.1`.

## Documentation Requirements

Every release PR must keep these surfaces aligned:

- `CHANGELOG.md`
- `docs/releases/vX.Y.Z-release-notes.md`
- `docs/plans/README.md`
- release-specific site changelog or synchronization docs when applicable

If a planned feature slate is renamed because the release class changes, rename
the plan files and update all links in the same PR. Do not leave stale version
numbers as placeholders.
