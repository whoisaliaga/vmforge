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
import shutil
import stat
import subprocess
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


def assert_file_mode(path, expected):
    actual = stat.S_IMODE(os.stat(path).st_mode)
    if actual != expected:
        raise AssertionError("mode of %r is %04o, want %04o" % (path, actual, expected))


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

    module.validate_action({
        "do": "fetch_file",
        "url": "https://github.com/example/file.txt",
        "sha256": "a" * 64,
        "dest": "/opt/example/file.txt",
        "mode": "0644",
    })
    module.validate_action({
        "do": "selfsigned_cert",
        "cn": "probe.lab",
        "cert": "/etc/vmforge/probe.crt",
        "key": "/etc/vmforge/probe.key",
        "days": 30,
    })
    module.validate_action({"do": "systemd_restart", "unit": "node_exporter.service"})
    module.validate_action({
        "do": "install_file",
        "src": "/etc/vmforge/staged/app.conf",
        "dest": "/etc/app/app.conf",
        "mode": "0644",
    })

    base_install = {
        "do": "install_file",
        "src": "/etc/vmforge/staged/app.conf",
        "dest": "/etc/app/app.conf",
        "mode": "0644",
    }
    for mode in ("0644", "0755", "0600", "0640"):
        module.validate_action(dict(base_install, mode=mode))
    for action, fragment in (
        (dict(base_install, src="relative/app.conf"), "invalid path"),
        (dict(base_install, src="/etc/../app.conf"), "invalid path"),
        (dict(base_install, src="/staged;rm"), "invalid path"),
        (dict(base_install, src="/staged\n"), "invalid path"),
        (dict(base_install, dest="relative/app.conf"), "invalid path"),
        (dict(base_install, dest="/etc/../app.conf"), "invalid path"),
        (dict(base_install, dest="/dest;rm"), "invalid path"),
        (dict(base_install, mode="0777"), "mode"),
        (dict(base_install, mode="644"), "mode"),
        (dict(base_install, extra="x"), "unknown field"),
    ):
        assert_invalid(module, action, fragment)
    for field in ("src", "dest", "mode"):
        missing = dict(base_install)
        del missing[field]
        assert_invalid(module, missing, "missing field")

    base_fetch_file = {
        "do": "fetch_file",
        "url": "https://github.com/example/file.txt",
        "sha256": "a" * 64,
        "dest": "/opt/example/file.txt",
        "mode": "0644",
    }
    for mode in ("0644", "0755", "0600", "0640"):
        module.validate_action(dict(base_fetch_file, mode=mode))
    for action, fragment in (
        (dict(base_fetch_file, url="http://github.com/example/file.txt"), "https"),
        (dict(base_fetch_file, url="https://evil.example/file.txt"), "host"),
        (dict(base_fetch_file, url="https://github.com@evil.example/x"), "credentials"),
        (dict(base_fetch_file, url="https://github.com/a b"), "invalid url"),
        (dict(base_fetch_file, url="https://github.com/a\n"), "invalid url"),
        (dict(base_fetch_file, sha256="A" * 64), "sha256"),
        (dict(base_fetch_file, sha256="abc"), "sha256"),
        (dict(base_fetch_file, dest="/opt/../etc"), "invalid path"),
        (dict(base_fetch_file, dest="relative/path"), "invalid path"),
        (dict(base_fetch_file, dest="/opt/x;rm"), "invalid path"),
        (dict(base_fetch_file, dest="/opt/x\n"), "invalid path"),
        (dict(base_fetch_file, sha256="a" * 64 + "\n"), "sha256"),
        (dict(base_fetch_file, mode="0777"), "mode"),
        (dict(base_fetch_file, mode="644"), "mode"),
        (dict(base_fetch_file, mode=0o644), "mode"),
        (dict(base_fetch_file, extra="x"), "unknown field"),
    ):
        assert_invalid(module, action, fragment)
    missing_mode = dict(base_fetch_file)
    del missing_mode["mode"]
    assert_invalid(module, missing_mode, "missing field")

    base_cert = {
        "do": "selfsigned_cert",
        "cn": "probe.lab",
        "cert": "/etc/vmforge/probe.crt",
        "key": "/etc/vmforge/probe.key",
        "days": 30,
    }
    module.validate_action(dict(base_cert, cn="a"))
    module.validate_action(dict(base_cert, days=1))
    module.validate_action(dict(base_cert, days=3650))
    for action, fragment in (
        (dict(base_cert, cn=""), "cn"),
        (dict(base_cert, cn="-probe.lab"), "cn"),
        (dict(base_cert, cn="probe_lab"), "cn"),
        (dict(base_cert, cn="probe.lab."), "cn"),
        (dict(base_cert, cn="probe.lab\n"), "cn"),
        (dict(base_cert, cn="a" * 254), "cn"),
        (dict(base_cert, days=0), "days"),
        (dict(base_cert, days=3651), "days"),
        (dict(base_cert, days=-1), "days"),
        (dict(base_cert, days="30"), "days"),
        (dict(base_cert, days=True), "days"),
        (dict(base_cert, cert="relative/cert"), "invalid path"),
        (dict(base_cert, cert="/etc/../cert"), "invalid path"),
        (dict(base_cert, key="/etc/key;rm"), "invalid path"),
        (dict(base_cert, extra="x"), "unknown field"),
    ):
        assert_invalid(module, action, fragment)
    missing_cn = dict(base_cert)
    del missing_cn["cn"]
    assert_invalid(module, missing_cn, "missing field")

    base_restart = {"do": "systemd_restart", "unit": "node_exporter.service"}
    for action, fragment in (
        (dict(base_restart, unit="../evil.service"), "invalid unit"),
        (dict(base_restart, unit="-x.service"), "invalid unit"),
        (dict(base_restart, unit="--now.service"), "invalid unit"),
        (dict(base_restart, unit="node_exporter"), "invalid unit"),
        (dict(base_restart, unit="node_exporter.service\n"), "invalid unit"),
        (dict(base_restart, extra="x"), "unknown field"),
    ):
        assert_invalid(module, action, fragment)
    missing_unit = dict(base_restart)
    del missing_unit["unit"]
    assert_invalid(module, missing_unit, "missing field")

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


def test_fetch_file(module):
    with tempfile.TemporaryDirectory() as tmp:
        payload = b"checksum payload\n"
        digest = hashlib.sha256(payload).hexdigest()
        original_urlopen = module.urllib.request.urlopen

        def fake_urlopen(url, timeout=None):
            return io.BytesIO(payload)

        module.urllib.request.urlopen = fake_urlopen
        try:
            dest = os.path.join(tmp, "nested", "dir", "file.txt")
            action = {
                "do": "fetch_file",
                "url": "https://github.com/example/file.txt",
                "sha256": digest,
                "dest": dest,
                "mode": "0640",
            }
            module.fetch_file(action)
            with open(dest, "rb") as handle:
                if handle.read() != payload:
                    raise AssertionError("fetch_file wrote the wrong content")
            assert_file_mode(dest, 0o640)

            for mode in ("0644", "0755", "0600", "0640"):
                mode_dest = os.path.join(tmp, "modes", mode + ".txt")
                module.fetch_file(dict(action, dest=mode_dest, mode=mode))
                assert_file_mode(mode_dest, int(mode, 8))

            mismatch_dest = os.path.join(tmp, "mismatch", "file.txt")
            assert_raises(module.ActionError, module.fetch_file, dict(action, dest=mismatch_dest, sha256="0" * 64))
            if os.path.exists(mismatch_dest):
                raise AssertionError("sha256 mismatch left a file at dest %r" % mismatch_dest)
            mismatch_parent = os.path.dirname(mismatch_dest)
            if os.path.isdir(mismatch_parent):
                leftovers = os.listdir(mismatch_parent)
                if leftovers:
                    raise AssertionError("sha256 mismatch left temporary files: %r" % leftovers)

            existing = os.path.join(tmp, "existing.txt")
            with open(existing, "wb") as handle:
                handle.write(b"keep")
            assert_raises(module.ActionError, module.fetch_file, dict(action, dest=existing, sha256="0" * 64))
            with open(existing, "rb") as handle:
                if handle.read() != b"keep":
                    raise AssertionError("sha256 mismatch modified the existing dest")

            module.fetch_file(dict(action, dest=existing, mode="0600"))
            with open(existing, "rb") as handle:
                if handle.read() != payload:
                    raise AssertionError("fetch_file did not atomically replace an existing dest")
            assert_file_mode(existing, 0o600)
        finally:
            module.urllib.request.urlopen = original_urlopen


def test_install_file(module):
    with tempfile.TemporaryDirectory() as tmp:
        source = os.path.join(tmp, "staged", "app.conf")
        os.makedirs(os.path.dirname(source))
        payload = b"server { listen 443 ssl; }\n"
        with open(source, "wb") as handle:
            handle.write(payload)

        for mode in ("0644", "0600", "0640", "0755"):
            dest = os.path.join(tmp, "final", mode + ".conf")
            module.install_file({
                "do": "install_file",
                "src": source,
                "dest": dest,
                "mode": mode,
            })
            with open(dest, "rb") as handle:
                if handle.read() != payload:
                    raise AssertionError("install_file wrote the wrong content")
            assert_file_mode(dest, int(mode, 8))

        existing = os.path.join(tmp, "existing.conf")
        with open(existing, "wb") as handle:
            handle.write(b"keep")
        module.install_file({"do": "install_file", "src": source, "dest": existing, "mode": "0600"})
        with open(existing, "rb") as handle:
            if handle.read() != payload:
                raise AssertionError("install_file did not atomically replace an existing dest")
        assert_file_mode(existing, 0o600)

        missing = os.path.join(tmp, "missing-dir", "missing.conf")
        assert_raises(module.ActionError, module.install_file, {
            "do": "install_file",
            "src": os.path.join(tmp, "nope.conf"),
            "dest": missing,
            "mode": "0644",
        })
        if os.path.exists(missing):
            raise AssertionError("missing source left a destination file")
        leftovers = os.listdir(os.path.dirname(missing)) if os.path.isdir(os.path.dirname(missing)) else []
        if leftovers:
            raise AssertionError("missing source left temporary files: %r" % leftovers)

        link_source = os.path.join(tmp, "link.conf")
        os.symlink(source, link_source)
        untouched = os.path.join(tmp, "untouched.conf")
        with open(untouched, "wb") as handle:
            handle.write(b"keep")
        assert_raises(module.ActionError, module.install_file, {
            "do": "install_file",
            "src": link_source,
            "dest": untouched,
            "mode": "0644",
        })
        with open(untouched, "rb") as handle:
            if handle.read() != b"keep":
                raise AssertionError("rejected symlink source modified the existing dest")

        directory_source = os.path.join(tmp, "staged")
        assert_raises(module.ActionError, module.install_file, {
            "do": "install_file",
            "src": directory_source,
            "dest": os.path.join(tmp, "from-dir.conf"),
            "mode": "0644",
        })
        assert_raises(module.ActionError, module.install_file, {
            "do": "install_file",
            "src": source,
            "dest": os.path.join(tmp, "bad.conf"),
            "mode": "0777",
        })
        if os.path.exists(os.path.join(tmp, "from-dir.conf")) or os.path.exists(os.path.join(tmp, "bad.conf")):
            raise AssertionError("invalid install_file created a destination file")


def test_selfsigned_cert(module):
    with tempfile.TemporaryDirectory() as tmp:
        cert = os.path.join(tmp, "tls", "cert.pem")
        key = os.path.join(tmp, "tls", "private", "key.pem")
        action = {
            "do": "selfsigned_cert",
            "cn": "probe.lab",
            "cert": cert,
            "key": key,
            "days": 30,
        }
        invalid_action = dict(action, cn="-probe.lab")
        assert_raises(module.ActionError, module.selfsigned_cert, invalid_action)
        if os.path.exists(cert) or os.path.exists(key):
            raise AssertionError("invalid selfsigned_cert action created files")

        if shutil.which("openssl") is None:
            print("openssl not available; skipping selfsigned_cert end-to-end checks")
            return

        observed_umasks = []
        original_run_command = module.run_command

        def wrapped_run_command(argv):
            with open("/proc/self/status", "r", encoding="utf-8") as handle:
                for line in handle:
                    if line.startswith("Umask:"):
                        observed_umasks.append(line.split()[1])
                        break
            return original_run_command(argv)

        module.run_command = wrapped_run_command
        try:
            module.selfsigned_cert(action)
        finally:
            module.run_command = original_run_command

        if not os.path.isfile(cert) or not os.path.isfile(key):
            raise AssertionError("selfsigned_cert did not create cert and key")
        assert_file_mode(key, 0o600)
        assert_file_mode(cert, 0o644)
        if observed_umasks and observed_umasks[0] != "0077":
            raise AssertionError("openssl ran with umask %s, want 0077" % observed_umasks[0])

        subject = subprocess.run(
            ["openssl", "x509", "-in", cert, "-noout", "-subject"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
        issuer = subprocess.run(
            ["openssl", "x509", "-in", cert, "-noout", "-issuer"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()
        subject_value = subject.split("=", 1)[1].replace(" ", "") if "=" in subject else subject
        issuer_value = issuer.split("=", 1)[1].replace(" ", "") if "=" in issuer else issuer
        if "CN=probe.lab" not in subject_value:
            raise AssertionError("certificate subject %r does not contain CN=probe.lab" % subject)
        if subject_value != issuer_value:
            raise AssertionError("certificate is not self-signed: subject=%r issuer=%r" % (subject, issuer))
        if subprocess.run(["openssl", "verify", "-CAfile", cert, cert], capture_output=True).returncode != 0:
            raise AssertionError("certificate does not verify against itself")
        if subprocess.run(["openssl", "x509", "-in", cert, "-noout", "-checkend", "0"], capture_output=True).returncode != 0:
            raise AssertionError("certificate is expired or not yet valid")

        with open(cert, "wb") as handle:
            handle.write(b"old cert")
        with open(key, "wb") as handle:
            handle.write(b"old key")
        os.chmod(cert, 0o600)
        os.chmod(key, 0o666)
        module.selfsigned_cert(action)
        assert_file_mode(key, 0o600)
        assert_file_mode(cert, 0o644)
        if subprocess.run(["openssl", "x509", "-in", cert, "-noout"], capture_output=True).returncode != 0:
            raise AssertionError("selfsigned_cert did not atomically replace existing files")


def test_systemd_restart(module):
    calls = []
    original_run_command = module.run_command
    module.run_command = lambda argv: calls.append(list(argv))
    try:
        module.systemd_restart({"do": "systemd_restart", "unit": "node_exporter.service"})
        expected = [["systemctl", "daemon-reload"], ["systemctl", "restart", "node_exporter.service"]]
        if calls != expected:
            raise AssertionError("systemd_restart commands = %r, want %r" % (calls, expected))
        calls.clear()
        assert_raises(module.ActionError, module.systemd_restart, {"do": "systemd_restart", "unit": "-x.service"})
        if calls:
            raise AssertionError("systemd_restart ran commands for an invalid unit: %r" % calls)
    finally:
        module.run_command = original_run_command


def test_validate_only(module):
    with tempfile.TemporaryDirectory() as tmp:
        state = os.path.join(tmp, "state")
        good_documents = [
            ("fetch_file", {"actions": [{
                "do": "fetch_file",
                "url": "https://github.com/example/file.txt",
                "sha256": "a" * 64,
                "dest": "/opt/example/file.txt",
                "mode": "0644",
            }]}),
            ("selfsigned_cert", {"actions": [{
                "do": "selfsigned_cert",
                "cn": "probe.lab",
                "cert": "/etc/vmforge/probe.crt",
                "key": "/etc/vmforge/probe.key",
                "days": 30,
            }]}),
            ("systemd_restart", {"actions": [{"do": "systemd_restart", "unit": "node_exporter.service"}]}),
            ("install_file", {"actions": [{
                "do": "install_file",
                "src": "/etc/vmforge/staged/app.conf",
                "dest": "/etc/app/app.conf",
                "mode": "0644",
            }]}),
        ]
        bad_documents = [
            ("bad fetch_file", {"actions": [{
                "do": "fetch_file",
                "url": "https://github.com/example/file.txt",
                "sha256": "a" * 64,
                "dest": "/opt/example/file.txt",
                "mode": "0777",
            }]}),
            ("bad selfsigned_cert", {"actions": [{
                "do": "selfsigned_cert",
                "cn": "probe.lab",
                "cert": "/etc/vmforge/probe.crt",
                "key": "/etc/vmforge/probe.key",
                "days": 0,
            }]}),
            ("bad systemd_restart", {"actions": [{"do": "systemd_restart", "unit": "-x.service"}]}),
            ("bad install_file", {"actions": [{
                "do": "install_file",
                "src": "/etc/vmforge/staged/app.conf",
                "dest": "/etc/app/app.conf",
                "mode": "0777",
            }]}),
        ]
        for label, document in good_documents:
            path = os.path.join(tmp, "good-" + label + ".json")
            with open(path, "w", encoding="utf-8") as handle:
                json.dump(document, handle)
            if module.main(["vmforge-actions", "--validate-only", path], state) != 0:
                raise AssertionError("--validate-only rejected valid %s document" % label)
        for label, document in bad_documents:
            path = os.path.join(tmp, label.replace(" ", "-") + ".json")
            with open(path, "w", encoding="utf-8") as handle:
                json.dump(document, handle)
            if module.main(["vmforge-actions", "--validate-only", path], state) != 1:
                raise AssertionError("--validate-only accepted %s document" % label)
        if os.path.exists(state):
            raise AssertionError("--validate-only touched the state directory")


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
    test_fetch_file(module)
    test_install_file(module)
    test_selfsigned_cert(module)
    test_systemd_restart(module)
    test_validate_only(module)
    test_markers(module)
    print("actions self-test ok")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
