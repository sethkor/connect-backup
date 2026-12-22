#!/usr/bin/env python3
"""Check that every link within the documentation resolves: the file is in the repository, and the heading exists.

Reads every tracked Markdown file, and the README and docs/ links in the files that ship them to users (SHIPPED).
Links to other sites aren't checked. Run it from anywhere in the repository; CI's lint job runs it on every pull
request. Exits 1 if a link is broken, naming each.
"""
import os
import re
import subprocess
import sys

OWN = re.compile(r"https://github\.com/sethkor/connect-backup/blob/master/")
SHIPPED = [".goreleaser.yml", "permission_hint.go"]


def lines(path):
    """A Markdown file's numbered lines, without its fenced code blocks."""
    fence = None
    with open(path, encoding="utf-8") as f:
        for n, line in enumerate(f, 1):
            mark = re.match(r"\s*(`{3,}|~{3,})", line)
            if fence:
                if mark and mark[1].startswith(fence) and not line.strip().strip(fence[0]):
                    fence = None
            elif mark:
                fence = mark[1]
            else:
                yield n, line


def anchors(path):
    """The anchors GitHub gives a file's headings; a repeated heading gets -1, -2 and so on."""
    seen, out = {}, set()
    for _, line in lines(path):
        heading = re.match(r" {0,3}#{1,6}\s+(.*?)(\s+#+)?\s*$", line)
        if not heading:
            continue
        text = re.sub(r"!?\[([^\]]*)\]\([^)]*\)", r"\1", heading[1])
        slug = re.sub(r"[^\w\- ]", "", text.lower()).replace(" ", "-")
        count = seen.get(slug, 0)
        seen[slug] = count + 1
        out.add(f"{slug}-{count}" if count else slug)
    return out


def main():
    root = subprocess.check_output(["git", "rev-parse", "--show-toplevel"], text=True).strip()
    os.chdir(root)
    # Tracked names, not the disk's: a Mac's disk would accept the wrong case
    files = set(subprocess.check_output(["git", "ls-files", "-z"], text=True).split("\0")) - {""}
    dirs = {"."}
    for f in files:
        while f := os.path.dirname(f):
            dirs.add(f)

    links = []  # (file, line, the link as written, its target from the root)
    for path in sorted(f for f in files if f.endswith(".md")):
        for n, line in lines(path):
            line = re.sub(r"(`+)(?!`).*?(?<!`)\1(?!`)", "", line)
            found = re.findall(r"\]\(\s*<?([^)\s>]+)", line) + re.findall(r"^ {0,3}\[[^\]]+\]:\s+<?([^\s>]+)", line)
            for link in found:
                own = OWN.match(link)
                if own:
                    links.append((path, n, link, link[own.end():]))
                elif link.startswith("#"):
                    links.append((path, n, link, path + link))
                elif not re.match(r"[a-z][a-z0-9+.-]*:|//", link, re.I):
                    links.append((path, n, link, os.path.join(os.path.dirname(path), link)))
    for path in SHIPPED:
        before = len(links)
        with open(path, encoding="utf-8") as f:
            for n, line in enumerate(f, 1):
                for link in re.findall(r"/((?:README|docs/[\w/-]+)\.md(?:#[\w-]+)?)", line):
                    links.append((path, n, link, link))
        if len(links) == before:
            sys.exit(f"{path}: no README or docs/ link found; update SHIPPED in {os.path.relpath(__file__)}")

    broken = 0
    for path, n, link, target in links:
        name, _, anchor = target.partition("#")
        name = os.path.normpath(name)
        if name not in files and name not in dirs:
            why = "no such file"
        elif anchor and name.endswith(".md") and anchor not in anchors(name):
            why = "no such heading"
        else:
            continue
        broken += 1
        print(f"{path}:{n}: {link}: {why}")
    print(f"{len(links)} links checked, {broken} broken")
    return 1 if broken else 0


if __name__ == "__main__":
    sys.exit(main())
