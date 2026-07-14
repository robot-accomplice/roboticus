---
name: web-interaction-method
description: How to interact with the web reliably, and which browser method to prefer (native DOM tools first, Playwright and screenshots as deliberate fallbacks), when to switch, and why each is ordered the way it is.
version: 1.0.0
author: roboticus
triggers:
  - browser
  - web page
  - website
  - navigate to
  - fill the form
  - fill out the
  - on the site
  - apply on
  - playwright
  - screenshot the page
priority: 20
---

# Web interaction method

There are three ways to act on a web page. Prefer them in this order, and switch only for the reason
given. Reaching for the wrong one is the usual cause of a web task looping, overflowing, or acting on
an unauthenticated session.

## 1. Native DOM tools: PRIMARY, default to these
Read the page with browser_read_page (it returns the visible elements, each with a stable ref), then
act on a ref with browser_click / browser_type / browser_set_file_input. After any click or
navigation, read again: refs from an earlier read are stale.

Why they are primary:
- Governed. browser_type injects the operator's own personal data (identity_ref) and authorized login
  secrets (credential_ref) at the moment of actuation, without the values ever reaching you or the
  model, and page output is redacted for secrets. The other two methods have none of this.
- One session. They drive the single managed, already-logged-in browser. The other methods open a
  separate browser that is not logged in.
- Precise and cheap. Acting on a real observed ref never guesses, and superseded page reads are purged
  from context automatically, so multi-step navigation does not bloat the window.

Never construct, complete, or guess a URL or a CSS selector for an element you have not just read. If
you cannot see a link to a destination, read the current page and follow the ref that leads there.

## 2. Playwright MCP (mcp__playwright__*): FALLBACK, only when native cannot
Use it only when a native browser tool genuinely cannot accomplish a step: for example an element the
native path repeatedly fails to actuate that the page clearly has, or an interaction the native tools
do not support.

Why it is a fallback and not the default:
- It runs a SEPARATE browser that is not logged in and does not carry identity/credential injection.
- It returns a full page snapshot after every action, which floods the context if it is the path you
  take by default.

So reach for it deliberately, for the one step native could not do, then return to the native tools.

## 3. Screenshots (browser_screenshot): to SEE, not to act
Take a screenshot when you need to understand something the DOM read did not make clear: a canvas or
image-based UI, an ambiguous layout, or to verify a visual state such as an error banner or a rendered
result. A screenshot gives you no actionable refs and images are heavy, so use it to disambiguate and
then act through the native refs.

## Decision, in one line
Read the DOM and act on refs; if a native action truly cannot be done, fall back to Playwright for
that step only; if the page is visually unclear, screenshot to understand it and then act through refs.
When none of them works, report exactly what you observed rather than inventing a URL or a selector.
