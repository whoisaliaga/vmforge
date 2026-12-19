#!/usr/bin/env python3
"""Self-test for the embedded vmforge-actions interpreter.

Usage: actions_selftest.py <path-to-vmforge-actions.py>
Imports the interpreter by file path with importlib and verifies its pure
helpers plus fail-closed marker handling. It uses only temporary directories
outside the repository and never runs privileged actions.
"""
import hashlib
import importlib.util
import io
import json
import os
import sys
import tarfile
import tempfile


def load_interpreter(path):
    spec = importlib.util.spec_from_file_location("vmforge_actions", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        while True:
            chunk = handle.read(1 << 20)
            if not chunk:
                break
            digest.update(chunk)
    return digest.hexdigest()


def write_tar(path, entries):
    with tarfile.open(path, "w:gz") as tar:
        for entry in entries:
            info = tarfile.TarInfo(entry["name"])
            kind = entry.get("type")
            if kind == "symlink":
                info.type = tarfile.SYMTYPE
                info.linkname = entry["linkname"]
                tar.addfile(info)
            elif kind == "hardlink":
                info.type = tarfile.LNKTYPE
                info.linkname = entry["linkname"]
                tar.addfile(info)
            else:
                data = entry.get("data", b"")
                info.size = len(data)
                info.mode = 0o644
                tar.addfile(info, io.BytesIO(data))


def assert_raises(exception_type, function, *args, **kwargs):
    try:
        function(*args, **kwargs)
    except exception_type as exc:
        return exc
    raise AssertionError("expected %s from %s" % (exception_type.__name__, getattr(function, "__name__", function)))


def assert_invalid(module, action, fragment):
    try:
        module.validate_action(action)
    except module.ActionError as exc:
        if fragment not in str(exc):
            raise AssertionError("error %r does not contain %r" % (str(exc), fragment))
        return
    raise AssertionError("validate_action accepted invalid action: %r" % (action,))


def test_validation(module):
    module.validate_action({
        "do": "fetch_archive",
        "url": "https://github.com/example/archive.tar.gz",
        "sha256": "a" * 64,
        "dest": "/opt/example",
        "strip_components": 2,
    })
    module.validate_action({
        "do": "fetch_archive",
        "url": "https://github.com/example/archive.tar.gz",
        "sha256": "a" * 64,
        "dest": "/opt/example",
    })
    module.validate_action({"do": "systemd_enable", "unit": "node_exporter.service"})
    module.validate_action({
        "do": "firewall_apply",
        "default": "deny",
        "allow": [{"port": 22, "proto": "tcp"}, {"port": 9100, "proto": "tcp"}],
    })
    module.validate_action({"do": "firewall_apply", "default": "allow", "allow": []})

    base_fetch = {
        "do": "fetch_archive",
        "url": "https://github.com/example/archive.tar.gz",
        "sha256": "a" * 64,
        "dest": "/opt/example",
        "strip_components": 0,
    }
    assert_invalid(module, dict(base_fetch, url="http://github.com/example/archive.tar.gz"), "https")
    assert_invalid(module, dict(base_fetch, url="https://evil.example/archive.tar.gz"), "host")
    assert_invalid(module, dict(base_fetch, url="https://github.com@evil.example/x"), "credentials")
    assert_invalid(module, dict(base_fetch, sha256="A" * 64), "sha256")
    assert_invalid(module, dict(base_fetch, sha256="abc"), "sha256")
    assert_invalid(module, dict(base_fetch, dest="/opt/../etc"), "invalid path")
    assert_invalid(module, dict(base_fetch, dest="relative/path"), "invalid path")
    assert_invalid(module, dict(base_fetch, dest="/opt/x;rm"), "invalid path")
    assert_invalid(module, dict(base_fetch, strip_components=4), "strip_components")
    assert_invalid(module, dict(base_fetch, strip_components=-1), "strip_components")
    assert_invalid(module, dict(base_fetch, strip_components="1"), "strip_components")
    assert_invalid(module, dict(base_fetch, strip_components=True), "strip_components")
    assert_invalid(module, dict(base_fetch, extra="x"), "unknown field")
    missing_url = dict(base_fetch)
    del missing_url["url"]
    assert_invalid(module, missing_url, "missing field")
    assert_invalid(module, {"do": "shell", "cmd": "id"}, "unknown action")
    assert_invalid(module, {"do": "fetch_archive", "url": "https://github.com/x"}, "missing field")

    assert_invalid(module, {"do": "systemd_enable", "unit": "../evil.service"}, "invalid unit")
    assert_invalid(module, {"do": "systemd_enable", "unit": "Bad.service"}, "invalid unit")
    assert_invalid(module, {"do": "systemd_enable", "unit": "node_exporter"}, "invalid unit")
    assert_invalid(module, {"do": "systemd_enable", "unit": "-x.service"}, "invalid unit")
    assert_invalid(module, {"do": "systemd_enable", "unit": "--now.service"}, "invalid unit")
    assert_invalid(module, {"do": "systemd_enable", "unit": ".hidden.service"}, "invalid unit")
    assert_invalid(module, {"do": "systemd_enable", "unit": "node_exporter.service", "extra": 1}, "unknown field")

    firewall = {"do": "firewall_apply", "default": "deny", "allow": [{"port": 22, "proto": "tcp"}]}
    assert_invalid(module, dict(firewall, default="drop"), "firewall default")
    assert_invalid(module, dict(firewall, allow="22/tcp"), "must be a list")
    assert_invalid(module, dict(firewall, allow=[{"port": 0, "proto": "tcp"}]), "firewall port")
    assert_invalid(module, dict(firewall, allow=[{"port": 65536, "proto": "tcp"}]), "firewall port")
    assert_invalid(module, dict(firewall, allow=[{"port": True, "proto": "tcp"}]), "firewall port")
    assert_invalid(module, dict(firewall, allow=[{"port": 22, "proto": "icmp"}]), "firewall proto")
    assert_invalid(module, dict(firewall, allow=[{"port": 22, "proto": "tcp", "extra": 1}]), "unknown field")
    assert_invalid(module, dict(firewall, allow=[{"port": 22}]), "missing field")
    assert_invalid(module, dict(firewall, extra=1), "unknown field")

    for document in (
        [],
        {"actions": "nope"},
        {"actions": [], "extra": 1},
        {},
        {"actions": [{"do": "systemd_enable", "unit": "Bad"}]},
    ):
        assert_raises(module.ActionError, module.validate_document, document)


def test_archive(module):
    with tempfile.TemporaryDirectory() as tmp:
        good = os.path.join(tmp, "good.tgz")
        write_tar(good, [
            {"name": "pkg-1.0/bin/tool", "data": b"hello"},
            {"name": "pkg-1.0/share/doc.txt", "data": b"doc"},
            {"name": "pkg-1.0/bin/tool-link", "type": "symlink", "linkname": "tool"},
        ])
        good_sha = sha256_file(good)
        dest = os.path.join(tmp, "out")

        assert_raises(module.ActionError, module.extract_verified_archive, good, "0" * 64, dest, 1)
        if os.path.exists(dest):
            raise AssertionError("sha256 mismatch created destination %r" % dest)

        module.extract_verified_archive(good, good_sha, dest, 1)
        with open(os.path.join(dest, "bin", "tool"), "rb") as handle:
            if handle.read() != b"hello":
                raise AssertionError("stripped file content mismatch")
        if not os.path.exists(os.path.join(dest, "share", "doc.txt")):
            raise AssertionError("stripped second file missing")
        if os.path.exists(os.path.join(dest, "pkg-1.0")):
            raise AssertionError("strip_components left the stripped prefix behind")
        if not os.path.islink(os.path.join(dest, "bin", "tool-link")):
            raise AssertionError("safe symlink was not extracted")

        strip_dest = os.path.join(tmp, "out-no-strip")
        module.extract_verified_archive(good, good_sha, strip_dest, 0)
        with open(os.path.join(strip_dest, "pkg-1.0", "bin", "tool"), "rb") as handle:
            if handle.read() != b"hello":
                raise AssertionError("unstripped file content mismatch")

        bad_archives = [
            ("traversal", [{"name": "../escape", "data": b"x"}]),
            ("nested-traversal", [{"name": "pkg/../../escape", "data": b"x"}]),
            ("absolute", [{"name": "/etc/evil", "data": b"x"}]),
            ("absolute-link", [{"name": "dir/link", "type": "symlink", "linkname": "/etc/passwd"}]),
            ("relative-link-escape", [{"name": "link", "type": "symlink", "linkname": "../../etc/passwd"}]),
            ("hardlink-escape", [{"name": "link", "type": "hardlink", "linkname": "../../etc/passwd"}]),
        ]
        for label, entries in bad_archives:
            archive = os.path.join(tmp, label + ".tgz")
            write_tar(archive, entries)
            archive_sha = sha256_file(archive)
            bad_dest = os.path.join(tmp, "dest-" + label)
            assert_raises(module.ActionError, module.extract_verified_archive, archive, archive_sha, bad_dest, 0)
            if os.path.exists(bad_dest):
                raise AssertionError("%s created destination %r" % (label, bad_dest))
            if os.path.exists(os.path.join(tmp, "escape")):
                raise AssertionError("%s escaped the destination" % label)


def test_markers(module):
    with tempfile.TemporaryDirectory() as tmp:
        ok_doc = os.path.join(tmp, "ok.json")
        with open(ok_doc, "w", encoding="utf-8") as handle:
            json.dump({"actions": []}, handle)
        bad_doc = os.path.join(tmp, "bad.json")
        with open(bad_doc, "w", encoding="utf-8") as handle:
            json.dump({"actions": [{"do": "systemd_enable", "unit": "Bad"}]}, handle)

        state = os.path.join(tmp, "state")
        os.makedirs(state)
        with open(os.path.join(state, "actions.failed"), "w", encoding="utf-8") as handle:
            handle.write("stale failure\n")

        if module.main(["vmforge-actions", ok_doc], state) != 0:
            raise AssertionError("main rejected valid empty action document")
        if not os.path.exists(os.path.join(state, "actions.ok")):
            raise AssertionError("main did not write actions.ok")
        if os.path.exists(os.path.join(state, "actions.failed")):
            raise AssertionError("main did not remove stale actions.failed")

        if module.main(["vmforge-actions", bad_doc], state) != 1:
            raise AssertionError("main accepted invalid action document")
        failed_path = os.path.join(state, "actions.failed")
        if not os.path.exists(failed_path) or os.path.exists(os.path.join(state, "actions.ok")):
            raise AssertionError("fail-closed markers are wrong: ok=%r failed=%r" % (
                os.path.exists(os.path.join(state, "actions.ok")), os.path.exists(failed_path)))
        with open(failed_path, "r", encoding="utf-8") as handle:
            reason = handle.read()
        if "invalid unit" not in reason:
            raise AssertionError("actions.failed does not contain the reason: %r" % reason)
        if os.stat(failed_path).st_mode & 0o777 != 0o644:
            raise AssertionError("actions.failed mode is not 0644")

        validate_state = os.path.join(tmp, "validate-state")
        if module.main(["vmforge-actions", "--validate-only", ok_doc], validate_state) != 0:
            raise AssertionError("--validate-only rejected a valid document")
        if os.path.exists(validate_state):
            raise AssertionError("--validate-only touched the state directory")
        if module.main(["vmforge-actions", bad_doc, "--validate-only"], validate_state) != 1:
            raise AssertionError("--validate-only accepted an invalid document")
        if os.path.exists(validate_state):
            raise AssertionError("--validate-only wrote to the state directory on failure")


def main(argv):
    if len(argv) != 2:
        print("usage: actions_selftest.py <path-to-vmforge-actions.py>", file=sys.stderr)
        return 2
    module = load_interpreter(argv[1])
    test_validation(module)
    test_archive(module)
    test_markers(module)
    print("actions self-test ok")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
