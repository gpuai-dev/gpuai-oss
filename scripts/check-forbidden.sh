#!/usr/bin/env bash
# Fails if any tracked file contains a string that must never ship in
# GPU.ai Open Source: restricted vendor terms (only generic, vultr and mock may
# be named as suppliers), internal hostnames and deployment names, cloud
# account identifiers, hosted service endpoints, internal tracker and planning
# references, and anything shaped like a live credential.
#
# Usage, from anywhere inside the repository:
#   scripts/check-forbidden.sh            # scan tracked files
#   scripts/check-forbidden.sh FILE...    # scan only these files
#
# Regex rules are case-insensitive unless marked, and anchored on word
# boundaries, so ordinary words that merely contain a forbidden string do not
# match. Restricted terms are not spelled out here: they are matched by salted
# hash, see TERM_HASHES below. Allowed exceptions are listed in ALLOW, each
# with the reason it is safe.
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

if [ "$#" -gt 0 ]; then
  printf '%s\0' "$@" > "${TMPDIR:-/tmp}/check-forbidden.$$"
else
  git ls-files -z > "${TMPDIR:-/tmp}/check-forbidden.$$"
fi
trap 'rm -f "${TMPDIR:-/tmp}/check-forbidden.$$"' EXIT

python3 - "${TMPDIR:-/tmp}/check-forbidden.$$" <<'PY'
import hashlib
import re
import sys

# Restricted terms, stored as the first 16 hex characters of
# sha256(TERM_SALT + ":" + token). The value is the term number printed on a
# hit. A token is a term written in lower case with every character that is
# not a letter or a digit removed, so one entry covers the spaced, dotted,
# hyphenated, underscored and camel-case spellings of a name.
#
# To add a term, hash its token and add the result with the next number:
#   printf '%s' "<TERM_SALT>:<token>" | shasum -a 256 | cut -c1-16
TERM_SALT = "01aada9584604adc"
TERM_HASHES = {
    "b48bf26efbb5deb6": 1,
    "743520162ecceffe": 2,
    "9e9dcec91dbc9f71": 2,
    "473a5acf1f79d931": 3,
    "6ec7083bb7e1b0be": 4,
    "a8ef676b7e87b142": 4,
    "882c6d7f9bd1200b": 5,
    "2673922f0880978f": 5,
    "91470dfddc2aef81": 6,
    "e934741762379034": 6,
    "82455018e69e506e": 7,
    "307ce6db55b21813": 8,
    "2cfb719cf5a4fe07": 9,
    "a4d0b71b7c5191f2": 10,
    "818e5f1393e0cd90": 11,
    "82078b87085fb094": 11,
    "34d192ee0cbc573e": 12,
    "c2cc5fa4feba2859": 12,
    "c256faeb6a5bc044": 13,
    "126e84883fc19521": 14,
}

# (name, regex, flags).
I = re.IGNORECASE
RULES = [
    # Internal deployments, hostnames and hosted services.
    ("internal deployment name", r"\bgpuai-(?:prod|demo)\b", I),
    ("AWS endpoint", r"amazonaws\.com", I),
    ("AWS ARN with account id", r"\barn:aws[a-z-]*:[a-z0-9-]*:[a-z0-9-]*:\d{12}\b", I),
    ("AWS access key id", r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b", I),
    ("Sentry DSN", r"https?://[0-9a-f]{16,}@[a-z0-9.-]*sentry\.io", I),
    ("Sentry host", r"\bsentry\.io\b", I),
    ("Slack webhook", r"hooks\.slack\.com", I),
    ("Clerk instance", r"clerk\.accounts", I),
    # Live credentials.
    ("Stripe live key", r"\b[spr]k_live_", I),
    ("GPU.ai API key", r"\bgpuai_live_[A-Za-z0-9]{24,}", I),
    ("GitHub token", r"\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{40,}", I),
    ("Slack token", r"\bxox[abposr]-[A-Za-z0-9-]{10,}", I),
    ("OpenAI/Anthropic key", r"\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{32,}", I),
    ("private key", r"-----BEGIN (?:RSA |EC |DSA |OPENSSH )?PRIVATE KEY-----", I),
    # Internal tracker ids. Comments explain the code, not where a change was
    # tracked. Case-sensitive. Apart from the first, they must not follow a
    # letter, digit or hyphen, so region codes such as US-TX-3 do not match.
    ("tracker id", r"(?<![A-Za-z0-9])GPU-\d+\b", 0),
    ("tracker id", r"(?<![A-Za-z0-9-])(?:TMPL|SEC|BLOCK|WR|CR|PRIV|INFPRIV|RECON|TELEM|AUDIT|REGION|MKT|PUBAPI|VERIF|SERV|ALRT|ONBD|HG|MD)-\d{2}\b", 0),
    ("tracker id", r"(?<![A-Za-z0-9-])D-\d{2}(?:-\d{2})*\b(?!-)", 0),
    ("tracker id", r"(?<![A-Za-z0-9-])T-[a-z0-9]{2,3}-\d{2}[a-z]?\b", 0),
    # Planning markers.
    ("planning marker", r"\b(?:Phase|Wave|Pitfall)[ -]\d", 0),
    ("planning marker", r"\bPlans? \d|\bplan \d{2}-\d{2}\b|\bphase \d{2}\b", 0),
    ("planning marker", r"\.planning/|\b\d{2,3}-(?:PLAN|SUMMARY|RESEARCH|CONTEXT|PATTERNS)\b|\b(?:RESEARCH|CONTEXT|STATE|PATTERNS)\.md\b", 0),
    # Provenance phrases. Describe the behaviour, not where it was observed.
    ("provenance phrase", r"\b(?:real|actual|live) prod\b|\b(?:on|in|from|across|wedged|hit) prod\b", I),
    ("provenance phrase", r"\bprod (?:numbers?|incident|outage|battery|launch(?:es)?|billing|audit|data|rows|instances|shipped|billed)\b", I),
    ("provenance phrase", r"\bprod(?:uction)? \d{4}-\d{2}-\d{2}\b|\b\d{4}-\d{2}-\d{2} (?:prod |production )?incident\b", I),
]

# Allowed exceptions: (path regex, rule name or None for every regex rule,
# line regex, reason). Restricted terms have no exceptions.
ALLOW = [
    # The regex rules above are written out in this script.
    (r"^scripts/check-forbidden\.sh$", None, r".*", "the pattern list itself"),
]

compiled = [(n, re.compile(r, f)) for n, r, f in RULES]
allow = [(re.compile(p), n, re.compile(l)) for p, n, l, _ in ALLOW]

TOKEN = re.compile(r"[A-Za-z0-9]+")
CAMEL = re.compile(r"[A-Z]+(?![a-z])|[A-Z]?[a-z]+|[0-9]+")
JOINERS = " \t._-"
_memo = {}


def term(candidate):
    """Returns the term number for a lower-case token, or None."""
    if candidate not in _memo:
        digest = hashlib.sha256((TERM_SALT + ":" + candidate).encode()).hexdigest()[:16]
        _memo[candidate] = TERM_HASHES.get(digest)
    return _memo[candidate]


def restricted(line):
    """Yields (term number, start, end) for each restricted term in line."""
    prev = None
    for m in TOKEN.finditer(line):
        tok = m.group(0)
        n = term(tok.lower())
        if n:
            yield n, m.start(), m.end()
        # Two tokens joined by one separator: "a b", "a.b", "a-b", "a_b".
        if prev is not None and m.start() - prev.end() == 1 and line[prev.end()] in JOINERS:
            n = term((prev.group(0) + tok).lower())
            if n:
                yield n, prev.start(), m.end()
        # Camel-case pieces of one token, alone and in adjacent pairs.
        parts = list(CAMEL.finditer(tok))
        if len(parts) > 1:
            for i, p in enumerate(parts):
                n = term(p.group(0).lower())
                if n:
                    yield n, m.start() + p.start(), m.start() + p.end()
                if i + 1 < len(parts):
                    q = parts[i + 1]
                    n = term((p.group(0) + q.group(0)).lower())
                    if n:
                        yield n, m.start() + p.start(), m.start() + q.end()
        prev = m


paths = [p for p in open(sys.argv[1], "rb").read().decode().split("\0") if p]
hits = 0
for path in paths:
    try:
        data = open(path, "rb").read()
    except (IsADirectoryError, FileNotFoundError):
        continue
    if b"\0" in data[:8192]:
        continue  # binary
    text = data.decode("utf-8", "replace")
    for lineno, line in enumerate(text.splitlines(), 1):
        spans = sorted(set(restricted(line)), key=lambda s: (s[1], -s[2]))
        if spans:
            # Print the line with every restricted term masked, once per term.
            shown, pos = "", 0
            for _, start, end in spans:
                if start >= pos:
                    shown += line[pos:start] + "[...]"
                pos = max(pos, end)
            shown = (shown + line[pos:]).strip()[:160]
            for n in sorted({n for n, _, _ in spans}):
                hits += 1
                print(f"{path}:{lineno}: [restricted term {n:02d}] {shown}")
        seen = set()
        for name, rx in compiled:
            if name in seen or not rx.search(line):
                continue
            if any(p.search(path) and (an is None or an == name) and lx.search(line)
                   for p, an, lx in allow):
                continue
            seen.add(name)
            hits += 1
            print(f"{path}:{lineno}: [{name}] {line.strip()[:160]}")

if hits:
    print(f"\ncheck-forbidden: {hits} forbidden string(s) found", file=sys.stderr)
    sys.exit(1)
print(f"check-forbidden: OK ({len(paths)} files scanned)")
PY
