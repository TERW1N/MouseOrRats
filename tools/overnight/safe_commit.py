"""Stage explicit literal paths, validate the index and optionally publish main."""
import argparse
import os
from pathlib import Path
import stat
import sys
import subprocess
import tempfile

import common as c
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import auto_push_logs as publisher


class Refused(ValueError):
    pass


def git(root, *args, timeout=30, env_override=None):
    env = dict(os.environ, GIT_LITERAL_PATHSPECS="1", GIT_TERMINAL_PROMPT="0",
               GIT_EDITOR="true", GIT_SEQUENCE_EDITOR="true", LC_ALL="C")
    for key in ("GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
                "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE"):
        env.pop(key, None)
    env.update(env_override or {})
    call = c.run_bounded(["git", *args], timeout, cwd=root, env=env)
    if call.returncode:
        # Git diagnostics can contain paths, URLs or patch text supplied by a hook.
        raise RuntimeError("git {} failed (exit {})".format(args[0], call.returncode))
    return call.stdout


def names(output):
    return {os.fsdecode(item) for item in output.split(b"\0") if item}


def allowed(path):
    if c.forbidden_path(path) or ".." in Path(path).parts:
        raise Refused("forbidden path")
    scan(os.fsencode(path))


def physical(root, rel):
    allowed(rel)
    p = root
    for part in Path(rel).parts:
        p /= part
        if p.is_symlink():
            raise Refused("symbolic links are excluded")
    if p.exists():
        info = p.lstat()
        if not (stat.S_ISREG(info.st_mode) or stat.S_ISDIR(info.st_mode)):
            raise Refused("special file")
        if stat.S_ISREG(info.st_mode) and info.st_size >= c.MAX_BYTES:
            raise Refused("file reaches the byte limit")
    return p


def expand(root, raw_paths, cwd):
    if not raw_paths:
        raise Refused("explicit file or directory paths required")
    result = set()
    for item in raw_paths:
        try:
            rel = (cwd / item).relative_to(root).as_posix()
        except ValueError:
            raise Refused("path outside repository") from None
        if rel == ".":
            raise Refused("name a file or subdirectory explicitly")
        p = physical(root, rel)
        if p.is_dir():
            found = names(git(root, "ls-files", "--cached", "--others", "--exclude-standard",
                              "-z", "--", rel))
            for name in found:
                if physical(root, name).is_dir():
                    raise Refused("nested repository or submodule")
            result.update(found)
        else:
            result.add(rel)
    if not result:
        raise Refused("no files matched")
    return result


MARKERS = tuple(marker.encode("ascii") for marker in c.SECRET_PATTERNS)


def scan(data):
    if any(marker in data for marker in MARKERS):
        raise Refused("secret marker found")


def validate_blob(root, mode, oid, whole):
    if mode not in (b"100644", b"100755"):
        raise Refused("unexpected Git file mode")
    object_id = oid.decode("ascii")
    if int(git(root, "cat-file", "-s", object_id)) >= c.MAX_BYTES:
        raise Refused("indexed blob reaches the byte limit")
    if whole:
        scan(git(root, "cat-file", "blob", object_id))


def inspect_index(root, paths):
    changed = names(git(root, "diff", "--cached", "--name-only", "--no-renames", "-z"))
    for name in changed:
        allowed(name)
    if changed - paths:
        raise Refused("index contains paths outside the explicit selection")
    for rel in sorted(changed):
        entry = git(root, "ls-files", "--stage", "-z", "--", rel)
        if not entry:
            continue  # deletion
        fields = entry.split(b"\t", 1)[0].split()
        if len(fields) != 3 or fields[2] != b"0" or entry.count(b"\0") != 1:
            raise Refused("unmerged index entry")
        validate_blob(root, fields[0], fields[1], Path(rel).parts[0] == "logs")
        diff = git(root, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv",
                   "--no-renames", "--text", "--unified=0", "--", rel)
        in_hunk = False
        for line in diff.split(b"\n"):
            if line.startswith(b"@@ "):
                in_hunk = True
            elif in_hunk and line.startswith(b"+"):
                scan(line[1:])
    return changed


def verify_outgoing(root):
    commits = git(root, "rev-list", "--reverse", "origin/main..HEAD").splitlines()
    for oid in commits:
        rev = oid.decode("ascii")
        scan(git(root, "log", "-1", "--format=%B", rev))
        changed = names(git(root, "diff-tree", "--root", "-m", "-r", "--no-commit-id",
                            "--no-renames", "--name-only", "-z", rev))
        for rel in changed:
            allowed(rel)
            record = git(root, "ls-tree", "-z", rev, "--", rel)
            if record:
                mode, _, blob = record.split(b"\t", 1)[0].split()
                validate_blob(root, mode, blob, True)


def publish(root):
    # Use the project's index transaction. Autostashing the live recorder's open
    # file can replace its inode and silently lose every subsequent turn.
    repo = publisher.Repository(root)
    base = repo.ready()
    origin = publisher.origin_url(root)
    if origin != publisher.origin_url(root, push=True):
        raise Refused("fetch and push destinations differ")
    remote_ref = "refs/remotes/origin/main"
    old = publisher.git(root, "rev-parse", "--verify", "--quiet", remote_ref, check=False).stdout.strip()
    with tempfile.TemporaryDirectory(prefix="dats-night-publish-") as temp:
        work = Path(temp) / "work"
        git(root, "clone", "--quiet", "--shared", "--single-branch", "--no-tags", "-b", "main",
            "-o", "source", "--", str(root), str(work), timeout=60)
        if git(work, "rev-parse", "HEAD").decode().strip() != base:
            raise RuntimeError("main advanced during clone")
        for key in ("user.name", "user.email"):
            identity = publisher.git(root, "config", "--get", key, check=False)
            if not identity.returncode:
                git(work, "config", key, os.fsdecode(identity.stdout.rstrip(b"\n")))
        git(work, "remote", "add", "origin", origin)
        git(work, "pull", "--rebase", "--autostash", "origin", "main", timeout=60)
        for rel in names(git(work, "ls-tree", "-r", "--name-only", "-z", "HEAD")):
            allowed(rel)
        verify_outgoing(work)
        new = git(work, "rev-parse", "HEAD").decode().strip()
        if new != base:
            git(root, "fetch", "--no-tags", "--no-write-fetch-head", str(work), new, timeout=60)
            with repo.transaction(base) as index:
                for rel in names(git(root, "diff", "--no-renames", "--name-only", "-z", base, new)):
                    allowed(rel)
                    recording = rel == publisher.SUMMARY or (rel.startswith("logs/") and rel.endswith(".jsonl"))
                    if recording and os.path.lexists(root / rel):
                        raise Refused("upstream changes an existing recorder file")
                git(root, "read-tree", "-m", "-u", base, new, env_override=index)
                try:
                    repo.advance(base, new)
                except publisher.Problem:
                    git(root, "read-tree", "-m", "-u", new, base, env_override=index)
                    raise
        if repo.ready() != new:
            raise RuntimeError("local main changed before push")
        git(work, "push", "origin", "main", timeout=60)
        git(root, "update-ref", remote_ref, new, old.decode() if old else "0" * len(new))


def retry_of_head(root, message, paths):
    if git(root, "log", "-1", "--format=%B").rstrip(b"\n") != message.rstrip("\n").encode():
        return False
    previous = names(git(root, "diff-tree", "--root", "-r", "--no-commit-id", "--no-renames",
                         "--name-only", "-z", "HEAD"))
    return bool(previous) and previous <= paths


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument("message")
    parser.add_argument("--push", action="store_true")
    parser.add_argument("paths", nargs="*")
    args = parser.parse_intermixed_args(argv)
    try:
        cwd = Path.cwd()
        root = Path(os.fsdecode(git(cwd, "rev-parse", "--show-toplevel")).rstrip("\n"))
        with c.file_lock(c.GIT_LOCK):
            if root == c.REPO_ROOT and c.find_autopush_pids():
                raise RuntimeError("stop auto-push before taking the index")
            try:
                paths = expand(root, args.paths, cwd)
                if not args.message.strip():
                    raise Refused("empty commit message")
                scan(args.message.encode())
                if args.push and git(root, "branch", "--show-current").strip() != b"main":
                    raise Refused("--push requires checked-out main")
                for name in names(git(root, "ls-files", "--cached", "-z")):
                    allowed(name)
                staged = inspect_index(root, paths)
                to_add = []
                for rel in sorted(paths):
                    if not (root / rel).exists():
                        if not git(root, "ls-files", "-z", "--", rel):
                            if rel in staged or args.push:
                                continue  # Already staged or previously committed deletion.
                            raise Refused("file does not exist and is not tracked")
                    to_add.append(rel)
                try:
                    for rel in to_add:
                        git(root, "add", "--", rel)
                except (RuntimeError, OSError, subprocess.SubprocessError):
                    git(root, "reset", "--quiet", "--no-refresh")
                    raise
                if inspect_index(root, paths):
                    git(root, "commit", "-m", args.message)
                elif not args.push or not retry_of_head(root, args.message, paths):
                    raise Refused("no staged changes")
                if args.push:
                    publish(root)
            except Refused:
                git(root, "reset", "--quiet", "--no-refresh")
                raise
        print("committed and pushed" if args.push else "committed")
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError, publisher.Problem) as exc:
        print(str(exc), file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
