"""One native Windows check of Codex marketplace installation from public GitHub."""

import argparse
import hashlib
import os
from pathlib import Path
import platform
import re
import shutil
import struct
import subprocess
import tarfile
import tempfile


URL = "https://github.com/feenlace/mcp-1c.git"
REF = "qa/marketplace-11183b6-r2"
SOURCE = "167459a2e47f9fb3576f591bef3a98f087bfa9f5"
PACKAGE = "mcp-1c-windows-amd64"
ARCHIVE_MEMBER = "codex-x86_64-pc-windows-msvc.exe"
ARCHIVE_URL = "https://github.com/openai/codex/releases/download/rust-v0.174.0/" + ARCHIVE_MEMBER + ".tar.gz"
ARCHIVE_SHA256 = "be31880752bd4c4936beb41cd803794f664a608e4f6e0a20a696e5c75dbb7ebc"
CONFIG = "[analytics]\nenabled = false\n"


def first_error(stdout, stderr):
    details = (stderr + b"\n" + stdout).lower()
    known = (
        (rb"(could not find git|git executable.{0,50}not found|'git' is not recognized|failed to run git [^\n]*program not found)",
         "git-unavailable"),
        (rb"(filename too long|file name too long|filename or extension is too long|os error 206\b)", "path-too-long"),
        (rb"(invalid path '|unable to create file|unable to checkout working tree)", "git-working-tree"),
        (rb"(did not match any file\(s\) known to git|reference is not a tree|invalid reference)", "git-reference"),
        (rb"detected dubious ownership", "git-unsafe-ownership"),
        (rb"(authentication failed|could not read username|terminal prompts disabled)", "git-authentication"),
        (rb"(permission denied|access is denied|access denied)", "permission-denied"),
        (rb"(failed to connect|couldn't connect|connection refused|connection timed out|could not resolve)", "git-network"),
        (rb"(repository not found|does not appear to be a git repository|not a git repository)", "git-repository"),
        (rb"(invalid marketplace (manifest|file|source)|marketplace\.json.{0,30}not found)",
         "marketplace-manifest"),
        (rb"(cannot find the path specified|no such file or directory|path not found)", "path-unavailable"),
        (rb"(failed to clone|failed to fetch|git clone failed)", "git-transfer"),
    )
    category = next((name for pattern, name in known if re.search(pattern, details)), "unclassified-cli-error")
    phases = (
        (rb"failed to run git (clone|checkout) ", "git-spawn"),
        (rb"git clone [^\n]* failed with status ", "git-clone"),
        (rb"git checkout [^\n]* failed with status ", "git-checkout"),
        (rb"failed to create (temporary )?marketplace (install )?directory ", "codex-staging"),
        (rb"(failed to install marketplace at|failed to resolve marketplace (install root|destination parent)) ",
         "codex-install"),
        (rb"(config\.toml:|failed to (read|parse) (user )?config )", "codex-config"),
        (rb"(invalid marketplace file|marketplace manifest|marketplace file not found)", "codex-manifest"),
    )
    phase = next((name for pattern, name in phases if re.search(pattern, details)), "unknown")
    category += f" phase={phase} stderr-bytes={len(stderr)}"
    checkout = re.search(rb"git clone " + re.escape(URL.encode("ascii")) + rb" ([^\r\n]+?) failed with status ", stderr)
    if checkout:
        category += f" checkout-root-utf16={windows_length(checkout[1].decode('utf-8', 'replace'))}"
    codes = (("http", rb"(?:http (?:code |status )?|returned error: )([45][0-9]{2})\b"),
             ("curl", rb"\bcurl(?: exit)? ([1-9][0-9]?)\b"), ("os", rb"\bos error ([1-9][0-9]{0,4})\b"))
    for tag, pattern in codes:
        match = re.search(pattern, details)
        if match:
            category += f" {tag}={int(match[1])}"
    return category


def run(stage, argv, env, cwd, timeout):
    try:
        result = subprocess.run(argv, env=env, cwd=cwd, timeout=timeout, capture_output=True)
    except subprocess.TimeoutExpired:
        raise SystemExit(f"{stage}: deadline exceeded ({timeout}s)") from None
    if result.returncode:
        raise SystemExit(f"{stage}: exit {result.returncode} [{first_error(result.stdout, result.stderr)}]")
    return result.stdout


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def normalized(path):
    return path.read_bytes().replace(b"\r\n", b"\n")


def windows_length(path):
    return len(str(path).encode("utf-16-le")) // 2


def add_marketplace(executable, state, env, project, tracked_max, label, extra_args=(), timeout=65):
    # Codex 0.174.0 creates a six-character random staging suffix.
    resolved_state = state.resolve()
    checkout = resolved_state / ".tmp/marketplaces/.staging/marketplace-windows-000000/checkout"
    print(f"{label}: CODEX_HOME length={windows_length(resolved_state)} "
          f"estimated longest full checkout path={windows_length(checkout) + 1 + tracked_max} UTF-16 units", flush=True)
    run(label, [executable, "plugin", "marketplace", "add", *extra_args, "--ref", REF, URL], env, project, timeout)
    print(f"{label} PASS", flush=True)


def verify_installed(executable, git, state, env, project, source, label, timeout):
    marketplace = state / ".tmp/marketplaces/feenlace"
    revision = run(f"{label} installed marketplace revision", [git, "-C", marketplace, "rev-parse", "HEAD"], env, project, 10)
    if revision.strip() != SOURCE.encode("ascii"):
        raise SystemExit(f"{label} installed marketplace revision: unexpected source revision")
    run(f"{label} plugin add", [executable, "plugin", "add", PACKAGE + "@feenlace"], env, project, timeout)
    root = state / "plugins/cache/feenlace" / PACKAGE / "1.25.1"
    expected = source / "plugins" / PACKAGE
    for relative in ("bin/launch.cmd", ".codex-plugin/plugin.json", ".claude-plugin/plugin.json"):
        if not (root / relative).is_file() or normalized(root / relative) != normalized(expected / relative):
            raise SystemExit(f"{label} installed package verification: C mismatch for {relative}")
    catalog = Path(".claude-plugin/marketplace.json")
    if not (marketplace / catalog).is_file() or normalized(marketplace / catalog) != normalized(source / catalog):
        raise SystemExit(f"{label} installed package verification: C marketplace manifest does not match")
    print(f"{label} plugin add PASS; Git source {SOURCE}; four installed files match C; "
          f"launcher SHA-256 {digest(root / 'bin/launch.cmd')}", flush=True)


def verify(source, temp, short_temp):
    if platform.system() != "Windows" or platform.machine().lower() not in ("amd64", "x86_64"):
        raise SystemExit("native Windows x64 runner required")
    profile = temp / "Тест R&D"
    project = temp / "Empty project"
    profile.mkdir()
    project.mkdir()
    git_config = temp / "gitconfig"
    git_config.touch()
    state = short_temp / profile.name / "codex"
    state.mkdir(parents=True)
    (state / "config.toml").write_text(CONFIG, encoding="utf-8")
    env = {name: os.environ[name] for name in ("PATH", "SystemRoot", "WINDIR", "ComSpec", "PATHEXT")
           if name in os.environ}
    env.update({"HOME": str(profile), "USERPROFILE": str(profile), "CODEX_HOME": str(state),
                "APPDATA": str(profile / "AppData/Roaming"), "LOCALAPPDATA": str(profile / "AppData/Local"),
                "TEMP": str(temp), "TMP": str(temp), "GIT_CONFIG_GLOBAL": str(git_config), "GIT_CONFIG_NOSYSTEM": "1",
                "GIT_TERMINAL_PROMPT": "0", "GCM_INTERACTIVE": "never", "CODEX_DISABLE_TELEMETRY": "1", "CI": "1"})
    git = shutil.which("git")
    if not git:
        raise SystemExit("anonymous Git preflight: git executable is missing")
    listing = run("anonymous Git preflight", [git, "-c", "credential.helper=", "ls-remote", "--exit-code",
                  URL, "refs/heads/" + REF], env, project, 25)
    if listing.decode("ascii").split() != [SOURCE, "refs/heads/" + REF]:
        raise SystemExit("anonymous Git preflight: unexpected source revision")
    print("anonymous Git source", SOURCE, flush=True)
    paths = run("Read tracked candidate paths", [git, "ls-files", "-z"], env, source, 10).decode("utf-8").split("\0")
    tracked_max = max(map(windows_length, paths))
    print(f"Candidate longest tracked path={tracked_max} relative, "
          f"{windows_length(source) + 1 + tracked_max} absolute UTF-16 units", flush=True)

    archive = temp / "codex.tar.gz"
    curl = Path(env["SystemRoot"]) / "System32/curl.exe"
    run("verified Codex archive download", [curl, "--disable", "--fail", "--silent", "--location", "--proto", "=https",
        "--proto-redir", "=https", "--max-time", "115", "--output", archive, ARCHIVE_URL], env, project, 120)
    if digest(archive) != ARCHIVE_SHA256:
        raise SystemExit("verified Codex archive download: published SHA-256 mismatch")
    executable = temp / "codex.exe"
    with tarfile.open(archive, "r:gz") as contents:
        members = [entry for entry in contents.getmembers() if entry.isfile() and Path(entry.name).name == ARCHIVE_MEMBER]
        if len(members) != 1:
            raise SystemExit("verified Codex archive extraction: executable missing or ambiguous")
        with contents.extractfile(members[0]) as src, executable.open("wb") as dst:
            shutil.copyfileobj(src, dst)
    with executable.open("rb") as binary:
        header = binary.read(64)
        if not header.startswith(b"MZ"):
            raise SystemExit("expected Codex PE executable")
        binary.seek(struct.unpack_from("<I", header, 60)[0])
        if binary.read(6) != b"PE\0\0\x64\x86":
            raise SystemExit("expected native Codex x64 architecture")
    version = run("Codex version", [executable, "--version"], env, project, 15)
    if b"0.174.0" not in version.split():
        raise SystemExit("expected Codex CLI 0.174.0")
    print("verified native Codex CLI 0.174.0", digest(executable), flush=True)

    add_marketplace(executable, state, env, project, tracked_max, "Codex marketplace add")
    verify_installed(executable, git, state, env, project, source, "Codex", 65)

    deep_state = profile / state.name
    deep_state.mkdir()
    (deep_state / "config.toml").write_text(CONFIG, encoding="utf-8")
    deep_env = {**env, "CODEX_HOME": str(deep_state)}
    try:
        add_marketplace(executable, deep_state, deep_env, project, tracked_max, "Codex sparse marketplace add",
                        ("--sparse", ".claude-plugin", "--sparse", "plugins"), timeout=30)
        verify_installed(executable, git, deep_state, deep_env, project, source, "Codex sparse", 30)
    except SystemExit as failure:
        print(failure, flush=True)
        print("Optional sparse checkout did not pass", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source", type=Path)
    arguments = parser.parse_args()
    with (tempfile.TemporaryDirectory(prefix="marketplace-windows-public-") as temp_dir,
          tempfile.TemporaryDirectory(prefix="mp-", dir=Path(temp_dir).parent) as short_dir):
        verify(arguments.source.resolve(), Path(temp_dir), Path(short_dir))
