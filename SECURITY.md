# Security Policy

## Supported versions

Kopos ships frequent minor releases. Security fixes land on the latest released minor
version; older minors are not patched in place.

| Version | Supported |
| ------- | --------- |
| Latest released minor | Yes |
| Anything older | No, upgrade to the latest release |

Check your version with `kopos version`, and see [releases](https://github.com/Outrider-Labs/kopos-engine/releases)
for what is current.

## Reporting a vulnerability

Please report security issues privately. Do not open a public issue, pull request, or discussion
for a suspected vulnerability.

Two ways to reach us, in order of preference:

1. **GitHub private vulnerability reporting**, via the Security tab on this repository. This keeps
   the report, the discussion, and the eventual advisory in one place.
2. **Email jon@outrider.ae**, if you would rather not use GitHub or the report needs
   attachments that do not belong in an issue tracker.

You will get an acknowledgement that a human has read the report. Kopos is maintained by a
small team, so we do not promise a fixed response or remediation window. We would rather tell you
honestly when we can look at something than publish a service level we cannot keep. If a report
turns out to be a real vulnerability, we will tell you when a fix ships and credit you in the
advisory unless you ask us not to.

## What to include

The single most useful thing you can send is enough recorded state for us to reproduce the failure
rather than infer it:

- what you did, in enough detail to run it again
- what happened, and what you expected instead
- the version (`kopos version`), the operating system, and whether the daemon was running
- the relevant configuration, **with secrets removed**
- any log output or captured payloads, again with secrets removed

Never include API keys, wallet private keys, seed phrases, session cookies, or access tokens in a
report. If a credential has been exposed, rotate it first and tell us that it was exposed rather
than sending it.

## Scope

Kopos is an autonomous agent that runs on your own machine and, when you configure it to, holds
credentials, spends money, executes tools, and drives a browser. The areas where we most want to
hear about defects:

- **Authority and consent**: anything that lets a lower-authority input reach a decision reserved
  for the operator, including prompt injection that survives into an autonomous action
- **Financial paths**: the wallet, the treasury caps, and x402 payment authorization
- **Sandboxing and tool execution**: filesystem scoping, command execution, and the confinement
  applied to child processes. Note that OS-level process sandboxing is implemented on **Linux
  only** (Landlock). On macOS and Windows the platform sandbox is a no-op: the daemon warns at
  startup that child processes run unconfined, and filesystem scoping in the tool layer is what
  constrains them there. Reports that depend on that distinction are still in scope, and we would
  rather hear it stated than assumed
- **Child process environment and protected files**: a `bash` command, a plugin script and a stdio
  MCP server get only `PATH`, `HOME`, `USER`, `LANG`, `TERM`, `SHELL`, `TMPDIR` and the names in
  `sandbox.env_passthrough`. No `KOPOS_` variable reaches them. A confined `bash` command or plugin
  script cannot read the keystore, its `machine-id` key file, or the database with its `-wal` and
  `-shm` files. On Linux, Landlock can only allow access, so the grant on each directory above a
  protected file lists that directory and grants each other entry in it. The known limits are:
  1. A file or directory created later in such a directory is not readable by the confined child.
  2. In a writable root that holds a protected file, the child cannot create or remove entries in
     the directory that holds the file.
  3. The child cannot delete or replace the protected file.
  4. A symbolic link that points to a protected path, or to a directory above or below one, is
     not granted.
- **Secret handling**: any path that writes a credential somewhere it should not be, or reports one
  back through a channel
- **The local HTTP API**: authentication, authorization, and anything reachable off-loopback

Out of scope, because they are documented behavior rather than defects:

- The agent doing something you configured it to be allowed to do. Kopos advises, it does not
  parent, and permissive settings are honored on purpose.
- Findings that require an attacker who already has your user account on the host. A local agent
  with your credentials cannot be defended against you.
- Automated scanner output with no demonstrated impact on this codebase, in particular
  vulnerabilities reported against dependencies that this project does not call.

## Disclosure

We prefer coordinated disclosure. Give us a reasonable chance to ship a fix before publishing.
When a fix ships we publish a GitHub Security Advisory describing the issue and the affected
versions.

## Safe harbor

We will not pursue or support legal action against anyone who reports a vulnerability in good
faith, stays within the scope above, avoids privacy violations and service disruption, and does
not access or modify data that is not their own. There is no paid bounty program.
