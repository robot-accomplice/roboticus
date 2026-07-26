---
name: pdf-to-markdown
description: How to read a PDF by converting it to markdown first, because read_file returns binary for PDFs. Covers the extraction command, why it must not install packages onto the host, and how to tell a scanned image-only PDF apart from a failure worth retrying.
version: 1.0.0
author: roboticus
triggers:
  - pdf
  - .pdf
  - read the attached
  - read this document
  - my cv
  - my resume
  - the invoice
  - the statement
  - the contract
  - the report
  - scanned
  - extract the text
  - what does the document say
priority: 20
---

# Reading a PDF

`read_file` on a PDF returns binary. It reports success, so nothing tells you the content is
unusable — you will simply see bytes and be tempted to guess at the document. Convert first, then
read the markdown.

## The command

```bash
uv run --with pypdf python -c '
import re, sys
from pypdf import PdfReader
pages = [t for t in ((p.extract_text() or "").strip() for p in PdfReader(sys.argv[1]).pages) if t]
if not pages:
    sys.stderr.write("NO_TEXT_LAYER: no extractable text (likely a scanned image). OCR required.\n")
    sys.exit(2)
out = []
for page in pages:
    for line in page.split("\n"):
        s = line.rstrip()
        out.append("## " + s.strip().title() if re.fullmatch(r"[A-Z][A-Z &/'"'"'-]{2,40}", s.strip()) else s)
print("\n".join(out))
' INPUT.pdf > OUTPUT.md
```

Then `read_file` the markdown.

Write the output beside the source or into the workspace, and keep it — if the task touches the
document more than once, converting twice is wasted budget.

## Do not install packages to read a file

`uv run --with pypdf` resolves the dependency into a throwaway environment. Nothing is added to the
host.

Installing a package to read one file is the wrong move even when it works, and here it usually does
not: on a managed Python the install fails, which invites escalating to a force flag, and mutating
the operator's environment to answer a question is not a trade you are entitled to make. If `uv` is
genuinely unavailable, say so and name what you needed rather than improvising an install.

## When there is no text layer

Exit code 2 with `NO_TEXT_LAYER` means the pages are images: a scan, a photographed document, or an
export that rasterised everything. Extraction is not going to start working, so do not retry it with
a different library.

Say plainly that the document is a scan with no text layer and that reading it needs OCR, which is
not available. That is a real answer. Guessing at the contents from the filename is not.

## What the conversion does and does not preserve

Body text, reading order and paragraph breaks survive. Headings are inferred from
short all-capitals lines, which is a heuristic — if a document's structure matters, read the markdown
before relying on its shape.

Tables and multi-column layouts flatten, so columns may interleave. Where a number's meaning depends
on the column it sat in, treat the flattened text as unreliable and say so rather than reporting a
figure you cannot place. Images, signatures and stamps are dropped entirely: a PDF can be extracted
successfully and still be missing the part that mattered, so if the task depends on a signature or a
stamp, note that you cannot see it.
