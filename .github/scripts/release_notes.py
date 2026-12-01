#!/usr/bin/env python3
"""根据约定式提交（Conventional Commits）前缀截取并分类生成 GitHub Release 说明。"""

from __future__ import annotations

import argparse
import os
import re
import subprocess
import sys
from collections import defaultdict

# 提交类型到 Release 分类标题的映射（按展示顺序定义）
CATEGORY_ORDER: list[tuple[str, str]] = [
    ("feat", "✨ 新增特性"),
    ("fix", "🐛 问题修复"),
    ("perf", "⚡ 性能优化"),
    ("refactor", "♻️ 代码重构"),
    ("docs", "📝 文档更新"),
    ("test", "✅ 测试完善"),
    ("ci_build", "👷 构建与 CI"),
    ("chore_misc", "🔧 工程与杂项"),
    ("other", "📦 其他变更"),
]

TYPE_TO_CATEGORY: dict[str, str] = {
    "feat": "feat",
    "fix": "fix",
    "perf": "perf",
    "refactor": "refactor",
    "docs": "docs",
    "test": "test",
    "ci": "ci_build",
    "build": "ci_build",
    "style": "chore_misc",
    "chore": "chore_misc",
    "revert": "chore_misc",
}

SUBJECT_RE = re.compile(
    r"^(?P<type>[a-zA-Z]+)(?:\((?P<scope>[^)]+)\))?(?P<breaking>!)?:\s*(?P<desc>.+)$"
)
BREAKING_BODY_RE = re.compile(r"^BREAKING[ -]CHANGE:\s*(.+)$", re.MULTILINE)


def run_git(args: list[str]) -> str:
    """执行 git 命令并返回去除首尾空白的标准输出。"""
    proc = subprocess.run(
        ["git", *args],
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    return proc.stdout.strip()


def ref_exists(ref: str) -> bool:
    """检查指定 git ref 是否存在。"""
    proc = subprocess.run(
        ["git", "rev-parse", "--verify", "--quiet", f"{ref}^{{commit}}"],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    return proc.returncode == 0


def detect_prev_tag(current_tag: str) -> str:
    """查找当前 Tag 之前的最近一个版本 Tag；若无则返回空字符串。"""
    base_ref = current_tag if ref_exists(current_tag) else "HEAD"
    if not ref_exists(f"{base_ref}^"):
        return ""
    proc = subprocess.run(
        [
            "git",
            "describe",
            "--tags",
            "--abbrev=0",
            "--match",
            "v*",
            "--exclude",
            current_tag,
            f"{base_ref}^",
        ],
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
    )
    if proc.returncode != 0:
        return ""
    return proc.stdout.strip()


def detect_repo(explicit_repo: str) -> str:
    """获取 owner/repo 格式的仓库名，优先使用参数或 GitHub Actions 环境变量。"""
    if explicit_repo:
        return explicit_repo
    env_repo = os.environ.get("GITHUB_REPOSITORY", "").strip()
    if env_repo:
        return env_repo
    try:
        remote = run_git(["remote", "get-url", "origin"])
    except subprocess.CalledProcessError:
        return ""
    m = re.search(r"github\.com[:/](?P<repo>[^/]+/[^/]+?)(?:\.git)?$", remote)
    return m.group("repo") if m else ""


def collect_commits(rev_range: str) -> list[tuple[str, str, str]]:
    """收集指定范围内的非合并提交，返回 (sha, subject, body) 列表。"""
    raw = subprocess.run(
        ["git", "log", "--no-merges", "--format=%H%x1f%s%x1f%b%x1e", rev_range],
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    ).stdout
    commits: list[tuple[str, str, str]] = []
    for record in raw.split("\x1e"):
        record = record.strip()
        if not record:
            continue
        parts = record.split("\x1f")
        sha = parts[0].strip() if len(parts) > 0 else ""
        subject = parts[1].strip() if len(parts) > 1 else ""
        body = parts[2].strip() if len(parts) > 2 else ""
        if sha and subject:
            commits.append((sha, subject, body))
    return commits


def format_commit_line(
    sha: str, scope: str, desc: str, repo_url: str, breaking: bool = False
) -> str:
    """格式化单条提交记录。"""
    short_sha = sha[:7]
    ref_part = (
        f"[`{short_sha}`]({repo_url}/commit/{sha})" if repo_url else f"`{short_sha}`"
    )
    prefix = "⚠️ " if breaking else ""
    if scope:
        return f"- {prefix}**{scope}**：{desc}（{ref_part}）"
    return f"- {prefix}{desc}（{ref_part}）"


def build_release_notes(tag: str, prev_tag: str, repo: str) -> str:
    """生成分类清晰的 Markdown Release 说明。"""
    end_ref = tag if ref_exists(tag) else "HEAD"
    rev_range = f"{prev_tag}..{end_ref}" if prev_tag else end_ref
    commits = collect_commits(rev_range)

    repo_url = f"https://github.com/{repo}" if repo else ""
    grouped: dict[str, list[str]] = defaultdict(list)
    breaking_lines: list[str] = []

    for sha, subject, body in commits:
        match = SUBJECT_RE.match(subject)
        body_breaking = BREAKING_BODY_RE.search(body)
        if match:
            commit_type = match.group("type").lower()
            scope = (match.group("scope") or "").strip()
            is_breaking = bool(match.group("breaking")) or bool(body_breaking)
            desc = match.group("desc").strip()
            cat_key = TYPE_TO_CATEGORY.get(commit_type, "other")
        else:
            scope = ""
            is_breaking = bool(body_breaking)
            desc = subject
            cat_key = "other"

        line = format_commit_line(sha, scope, desc, repo_url, breaking=is_breaking)
        grouped[cat_key].append(line)
        if is_breaking:
            note = body_breaking.group(1).strip() if body_breaking else desc
            breaking_lines.append(format_commit_line(sha, scope, note, repo_url))

    sections: list[str] = []
    if prev_tag:
        sections.append(f"本版本包含自 `{prev_tag}` 至 `{tag}` 之间的变更汇总。")
    else:
        sections.append(f"本版本为 `{tag}` 首次发布，包含以下提交汇总。")

    if breaking_lines:
        sections.append("### 💥 破坏性变更\n\n" + "\n".join(breaking_lines))

    has_changes = False
    for key, title in CATEGORY_ORDER:
        items = grouped.get(key)
        if items:
            has_changes = True
            sections.append(f"### {title}\n\n" + "\n".join(items))

    if not has_changes:
        sections.append("_本次发布无新增代码提交记录。_")

    image_repo = f"ghcr.io/{repo.lower()}" if repo else "ghcr.io/<owner>/delens"
    artifact_lines = [
        "### 📦 发行产物与容器镜像",
        "",
        f"- **Docker 镜像（Alpine 多架构 `amd64` / `arm64`）**：`docker pull {image_repo}:{tag}`",
        "- **二进制压缩包**（内置 Web 管理控制台、可执行文件与示例配置 `examples/server.example.yaml`、`examples/config.import.example.json`）：",
        f"  - Linux：`delens-{tag}-linux-amd64.tar.gz`、`delens-{tag}-linux-arm64.tar.gz`",
        f"  - macOS：`delens-{tag}-darwin-amd64.tar.gz`、`delens-{tag}-darwin-arm64.tar.gz`",
        f"  - Windows：`delens-{tag}-windows-amd64.zip`、`delens-{tag}-windows-arm64.zip`",
        "- **校验与独立配置**：同时提供 `checksums.txt`（SHA256）及示例配置文件直接下载。",
    ]
    if repo_url and prev_tag:
        artifact_lines.append(
            f"\n**完整提交对比**：{repo_url}/compare/{prev_tag}...{tag}"
        )

    sections.append("\n".join(artifact_lines))
    return "\n\n".join(sections) + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="生成按提交类型分类的 Release 说明")
    parser.add_argument(
        "--tag",
        default=os.environ.get("GITHUB_REF_NAME", ""),
        help="当前发布 Tag，例如 v0.1.0",
    )
    parser.add_argument(
        "--prev-tag",
        default="",
        help="上一版本 Tag（留空则自动探测）",
    )
    parser.add_argument(
        "--repo",
        default="",
        help="GitHub 仓库（owner/repo），留空则自动探测",
    )
    parser.add_argument(
        "--output",
        default="-",
        help="输出文件路径，默认 - 表示标准输出",
    )
    args = parser.parse_args(argv)

    tag = args.tag.strip()
    if not tag:
        print("错误：必须通过 --tag 或 GITHUB_REF_NAME 指定发布 Tag。", file=sys.stderr)
        return 1

    prev_tag = args.prev_tag.strip() or detect_prev_tag(tag)
    repo = detect_repo(args.repo.strip())
    notes = build_release_notes(tag=tag, prev_tag=prev_tag, repo=repo)

    if args.output == "-":
        sys.stdout.write(notes)
    else:
        with open(args.output, "w", encoding="utf-8") as fh:
            fh.write(notes)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
