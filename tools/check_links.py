#!/usr/bin/env python3
"""README と docs の中のリンク先(ファイルと見出し)が実在するかを確かめる。

MkDocs の検査は日本語の見出しへのリンク切れを見つけないので、これで補う。
英語のページ(X.md)と日本語のページ(X.ja.md)が対になっていることと、
リンクが同じ言語のページを指していることも確かめる。
使い方: python3 tools/check_links.py   (リポジトリの直下で実行する。問題があれば 1 で終わる)
"""
import glob
import os
import re
import sys
import unicodedata

LINK = re.compile(r"!?\[[^\]]*\]\(([^)\s]+)\)")
HEADING = re.compile(r"^(#{1,6})\s+(.*?)\s*$")


def slug(title: str) -> str:
    """見出しからリンク先の名前を作る(GitHub と MkDocs の設定に合わせた形)。"""
    text = unicodedata.normalize("NFC", title).lower()
    text = re.sub(r"[^\w\- ]", "", text)
    return text.replace(" ", "-")


def anchors(path: str) -> set:
    found, in_fence = set(), False
    with open(path, encoding="utf-8") as f:
        for line in f:
            if line.startswith("```"):
                in_fence = not in_fence
            m = None if in_fence else HEADING.match(line)
            if m:
                found.add(slug(m.group(2)))
    return found


def is_ja(path: str) -> bool:
    return path.endswith(".ja.md")


def unpaired() -> list:
    """英語か日本語の片方しかないページ。"""
    pages = ["README.md", "README.ja.md"] + glob.glob("docs/*.md")
    missing = []
    for p in pages:
        other = p[: -len(".ja.md")] + ".md" if is_ja(p) else p[: -len(".md")] + ".ja.md"
        if not os.path.exists(other):
            missing.append(other)
    return sorted(set(missing))


def main() -> int:
    bad = 0
    for path in unpaired():
        print(f"{path}: 対になる言語のページがありません")
        bad += 1
    for src in ["README.md", "README.ja.md"] + sorted(glob.glob("docs/*.md")):
        if not os.path.exists(src):
            continue  # 上で報告済み
        in_fence = False
        with open(src, encoding="utf-8") as f:
            lines = f.readlines()
        for n, line in enumerate(lines, 1):
            if line.startswith("```"):
                in_fence = not in_fence
            if in_fence:
                continue
            for target in LINK.findall(line):
                if re.match(r"[a-z]+:", target):
                    continue  # 外部へのリンク
                path, _, frag = target.partition("#")
                dest = os.path.normpath(os.path.join(os.path.dirname(src), path)) if path else src
                if not os.path.exists(dest):
                    print(f"{src}:{n}: リンク先のファイルがありません: {target}")
                    bad += 1
                elif dest.endswith(".md") and is_ja(dest) != is_ja(src) and not os.path.basename(dest).startswith("README"):
                    print(f"{src}:{n}: 別の言語のページを指しています: {target}")
                    bad += 1
                elif frag and dest.endswith(".md") and frag not in anchors(dest):
                    print(f"{src}:{n}: リンク先の見出しがありません: {target}")
                    bad += 1
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
