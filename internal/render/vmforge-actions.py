#!/usr/bin/env python3
"""vmforge-actions: fixed, reviewed interpreter for typed actions.

Reads a JSON document of typed actions (data, never shell). Fails closed: the
first error stops execution, writes /var/lib/vmforge/actions.failed and exits
non-zero. Success writes /var/lib/vmforge/actions.ok.

Python 3 standard library only. No shell is ever invoked: every external
command is an argv list.
"""
import hashlib
import json
import os
import re
import subprocess
import sys
import tarfile
import tempfile
import urllib.parse
import urllib.request

STATE = "/var/lib/vmforge"
RE_PATH = re.compile(r"^/[A-Za-z0-9._/+-]{1,200}$")
RE_SHA256 = re.compile(r"^[0-9a-f]{64}$")
RE_UNIT = re.compile(r"^[a-z0-9][a-z0-9@._-]{0,99}\.service$")
ALLOWED_HOSTS = frozenset({"github.com"})  # defence in depth; integrity comes from the sha256 pin

# action name -> (allowed fields, required fields)
ACTION_FIELDS = {
    "fetch_archive": (
        frozenset({"do", "url", "sha256", "dest", "strip_components"}),
        frozenset({"do", "url", "sha256", "dest"}),
    ),
    "systemd_enable": (
        frozenset({"do", "unit"}),
        frozenset({"do", "unit"}),
    ),
    "firewall_apply": (
        frozenset({"do", "default", "allow"}),
        frozenset({"do", "default", "allow"}),
    ),
}
FIREWALL_RULE_FIELDS = frozenset({"port", "proto"})


class ActionError(Exception):
    pass


def log(msg):
    print("vmforge-actions:", msg, flush=True)


def _is_int(value):
    return isinstance(value, int) and not isinstance(value, bool)


def check_path(p):
    if not isinstance(p, str) or not RE_PATH.match(p):
        raise ActionError("invalid path: %r" % (p,))
    if ".." in p.split("/"):
        raise ActionError("invalid path: %r" % (p,))
    return p


def validate_url(url):
    if not isinstance(url, str):
        raise ActionError("invalid url: %r" % (url,))
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme != "https":
        raise ActionError("url must use https: %s" % url)
    if parsed.username is not None or parsed.password is not None:
        raise ActionError("url must not include credentials: %s" % url)
    host = parsed.hostname
    if host is None or host.lower() not in ALLOWED_HOSTS:
        raise ActionError("url host not allowed: %s" % url)
    return url


def validate_unit(unit):
    if not isinstance(unit, str) or not RE_UNIT.match(unit):
        raise ActionError("invalid unit: %r" % (unit,))
    return unit


def _validate_sha256(sha):
    if not isinstance(sha, str) or not RE_SHA256.match(sha):
        raise ActionError("invalid sha256: %r" % (sha,))
    return sha


def _validate_firewall_rule(rule):
    if not isinstance(rule, dict):
        raise ActionError("firewall rule must be an object")
    unknown = sorted(set(rule) - FIREWALL_RULE_FIELDS)
    if unknown:
        raise ActionError("unknown field %r for firewall rule" % (unknown[0],))
    missing = sorted(FIREWALL_RULE_FIELDS - set(rule))
    if missing:
        raise ActionError("missing field %r for firewall rule" % (missing[0],))
    port = rule["port"]
    if not _is_int(port) or not 1 <= port <= 65535:
        raise ActionError("firewall port must be an integer between 1 and 65535: %r" % (port,))
    proto = rule["proto"]
    if proto not in ("tcp", "udp"):
        raise ActionError("firewall proto must be tcp or udp: %r" % (proto,))
    return rule


def validate_action(action):
    if not isinstance(action, dict):
        raise ActionError("action must be an object")
    do = action.get("do")
    if not isinstance(do, str) or do not in ACTION_FIELDS:
        raise ActionError("unknown action %r" % (do,))
    allowed, required = ACTION_FIELDS[do]
    unknown = sorted(set(action) - allowed)
    if unknown:
        raise ActionError("unknown field %r for action %s" % (unknown[0], do))
    missing = sorted(required - set(action))
    if missing:
        raise ActionError("missing field %r for action %s" % (missing[0], do))

    if do == "fetch_archive":
        validate_url(action["url"])
        _validate_sha256(action["sha256"])
        check_path(action["dest"])
        strip = action.get("strip_components", 0)
        if not _is_int(strip) or not 0 <= strip <= 3:
            raise ActionError("strip_components must be an integer between 0 and 3")
    elif do == "systemd_enable":
        validate_unit(action["unit"])
    elif do == "firewall_apply":
        default = action["default"]
        if default not in ("deny", "allow"):
            raise ActionError("firewall default must be deny or allow: %r" % (default,))
        allow = action["allow"]
        if not isinstance(allow, list):
            raise ActionError("firewall allow must be a list")
        for index, rule in enumerate(allow):
            try:
                _validate_firewall_rule(rule)
            except ActionError as exc:
                raise ActionError("allow[%d]: %s" % (index, exc))
    return action


def validate_document(document):
    if not isinstance(document, dict):
        raise ActionError("document must be a JSON object")
    unknown = sorted(set(document) - {"actions"})
    if unknown:
        raise ActionError("unknown top-level field %r" % (unknown[0],))
    if "actions" not in document:
        raise ActionError("missing top-level field 'actions'")
    actions = document["actions"]
    if not isinstance(actions, list):
        raise ActionError("actions must be a list")
    for index, action in enumerate(actions):
        try:
            validate_action(action)
        except ActionError as exc:
            raise ActionError("actions[%d]: %s" % (index, exc))
    return actions


def verify_sha256(path, expected):
    _validate_sha256(expected)
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        while True:
            chunk = handle.read(1 << 20)
            if not chunk:
                break
            digest.update(chunk)
    got = digest.hexdigest()
    if got != expected:
        raise ActionError("sha256 mismatch: expected %s got %s" % (expected, got))
    return got


def _checked_tar_parts(name, what):
    if not isinstance(name, str) or not name or "\x00" in name:
        raise ActionError("invalid tar %s: %r" % (what, name))
    if name.startswith("/"):
        raise ActionError("absolute tar %s not allowed: %r" % (what, name))
    parts = []
    for part in name.split("/"):
        if part in ("", "."):
            continue
        if part == "..":
            raise ActionError("tar %s must not contain ..: %r" % (what, name))
        parts.append(part)
    return parts


def strip_and_check_members(members, strip):
    if not _is_int(strip) or not 0 <= strip <= 3:
        raise ActionError("strip_components must be an integer between 0 and 3")
    selected = []
    for member in members:
        parts = _checked_tar_parts(member.name, "member path")
        if member.issym() or member.islnk():
            link_parts = _checked_tar_parts(member.linkname, "link target")
            if not link_parts:
                raise ActionError("empty tar link target for %r" % (member.name,))
        if member.isdev() or member.ischr() or member.isblk() or member.isfifo():
            raise ActionError("special file not allowed in archive: %r" % (member.name,))
        if len(parts) <= strip:
            continue
        member.name = "/".join(parts[strip:])
        selected.append(member)
    return selected


def _extract_archive(archive_path, dest, strip):
    check_path(dest)
    with tarfile.open(archive_path, "r:gz") as tar:
        members = strip_and_check_members(tar.getmembers(), strip)
        os.makedirs(dest, exist_ok=True)
        tar.extractall(dest, members=members, filter="data")


def extract_verified_archive(archive_path, expected_sha, dest, strip=0):
    check_path(dest)
    if not _is_int(strip) or not 0 <= strip <= 3:
        raise ActionError("strip_components must be an integer between 0 and 3")
    verify_sha256(archive_path, expected_sha)
    _extract_archive(archive_path, dest, strip)


def run_command(argv):
    try:
        subprocess.run(argv, check=True)
    except FileNotFoundError:
        raise ActionError("command not found: %s" % (argv[0],))
    except subprocess.CalledProcessError as exc:
        raise ActionError("%s failed with exit status %d" % (" ".join(argv), exc.returncode))


def fetch_archive(action):
    validate_action(action)
    url = action["url"]
    sha = action["sha256"]
    dest = check_path(action["dest"])
    strip = action.get("strip_components", 0)
    handle, temp_path = tempfile.mkstemp(suffix=".tgz")
    try:
        with os.fdopen(handle, "wb") as tmp:
            with urllib.request.urlopen(url, timeout=90) as response:  # follows redirects
                while True:
                    chunk = response.read(1 << 20)
                    if not chunk:
                        break
                    tmp.write(chunk)
        extract_verified_archive(temp_path, sha, dest, strip)
        log("sha256 verified for %s" % url)
        log("extracted to %s" % dest)
    finally:
        try:
            os.unlink(temp_path)
        except FileNotFoundError:
            pass


def systemd_enable(action):
    validate_action(action)
    unit = action["unit"]
    run_command(["systemctl", "daemon-reload"])
    run_command(["systemctl", "enable", "--now", unit])
    log("enabled %s" % unit)


def firewall_apply(action):
    validate_action(action)
    default = action["default"]
    run_command(["ufw", "default", default, "incoming"])
    run_command(["ufw", "default", "allow", "outgoing"])
    for rule in action["allow"]:
        run_command(["ufw", "allow", "%d/%s" % (rule["port"], rule["proto"])])
    run_command(["ufw", "--force", "enable"])
    log("firewall applied (default incoming %s, %d allow rules)" % (default, len(action["allow"])))


HANDLERS = {
    "fetch_archive": fetch_archive,
    "systemd_enable": systemd_enable,
    "firewall_apply": firewall_apply,
}


def _parse_args(args):
    remaining = list(args)
    validate_only = False
    if "--validate-only" in remaining:
        validate_only = True
        remaining = [arg for arg in remaining if arg != "--validate-only"]
    if len(remaining) != 1 or remaining[0].startswith("-"):
        raise ActionError("usage: vmforge-actions.py [--validate-only] <actions.json>")
    return remaining[0], validate_only


def _remove_marker(path):
    try:
        os.unlink(path)
    except FileNotFoundError:
        pass


def _write_marker(state, name, content):
    os.makedirs(state, mode=0o755, exist_ok=True)
    path = os.path.join(state, name)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(content)
    os.chmod(path, 0o644)


def _read_document(path):
    with open(path, "r", encoding="utf-8") as handle:
        document = json.load(handle)
    return validate_document(document)


def main(argv, state=STATE):
    try:
        document_path, validate_only = _parse_args(argv[1:])
    except Exception as exc:
        print("vmforge-actions: invalid arguments: %s: %s" % (type(exc).__name__, exc), file=sys.stderr)
        return 1

    if validate_only:
        try:
            _read_document(document_path)
        except Exception as exc:
            print("vmforge-actions: invalid: %s: %s" % (type(exc).__name__, exc), file=sys.stderr)
            return 1
        return 0

    try:
        os.makedirs(state, mode=0o755, exist_ok=True)
        for marker in ("actions.ok", "actions.failed"):
            _remove_marker(os.path.join(state, marker))
    except Exception as exc:
        log("FAIL: cannot prepare state directory: %s: %s" % (type(exc).__name__, exc))
        return 1

    try:
        actions = _read_document(document_path)
        for index, action in enumerate(actions):
            log("action %d: %s" % (index, action["do"]))
            HANDLERS[action["do"]](action)
        _write_marker(state, "actions.ok", "ok\n")
    except Exception as exc:  # fail closed
        reason = "%s: %s" % (type(exc).__name__, exc)
        try:
            _write_marker(state, "actions.failed", reason + "\n")
        except Exception as marker_exc:
            log("cannot write actions.failed: %s: %s" % (type(marker_exc).__name__, marker_exc))
        log("FAIL: %s" % reason)
        return 1
    log("all actions ok")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
