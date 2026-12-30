#!/usr/bin/env python3
"""Offline Minisign keyring & SemVer 2.0.0 tag-boundary verifier for Temzunari.

Enforces `keys/minisign/keyring.json` lifecycle & tag-boundary invariants:
  1. `status == "revoked"` -> unconditionally rejected for ALL tags.
  2. `compromise_cutoff_tag != null`:
       - rejected if `status == "active"` (invalid keyring state);
       - rejected if `target_tag > compromise_cutoff_tag`.
  3. `valid_from_tag` -> requires `target_tag >= valid_from_tag` (inclusive).
  4. `status == "retired"` (or `successor_key_id != null`) -> requires
     `successor_key_id` to exist in `keys` and `target_tag < successor.valid_from_tag`
     (exclusive upper bound).
"""

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

SEMVER_RE = re.compile(
    r"^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    r"(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$"
)


def parse_semver(tag: str):
    m = SEMVER_RE.match(tag.strip())
    if not m:
        raise ValueError(f"invalid SemVer tag: {tag!r}")
    major, minor, patch = int(m.group(1)), int(m.group(2)), int(m.group(3))
    pre_raw = m.group(4)
    pre = []
    if pre_raw is not None:
        for ident in pre_raw.split("."):
            if not ident:
                raise ValueError(f"empty prerelease identifier in tag: {tag!r}")
            if ident.isdigit():
                if len(ident) > 1 and ident.startswith("0"):
                    raise ValueError(f"leading zero in numeric prerelease identifier: {tag!r}")
                pre.append((0, int(ident)))
            else:
                pre.append((1, ident))
    return (major, minor, patch, pre)


def cmp_semver(a_tag: str, b_tag: str) -> int:
    a = parse_semver(a_tag)
    b = parse_semver(b_tag)
    if a[:3] != b[:3]:
        return -1 if a[:3] < b[:3] else 1
    ap, bp = a[3], b[3]
    if not ap and not bp:
        return 0
    if not ap:
        return 1  # normal version > prerelease (SemVer 2.0.0 §11.3)
    if not bp:
        return -1
    for x, y in zip(ap, bp):
        if x == y:
            continue
        if x[0] != y[0]:
            return -1 if x[0] < y[0] else 1  # numeric < alphanumeric (§11.4.1)
        return -1 if x[1] < y[1] else 1
    if len(ap) != len(bp):
        return -1 if len(ap) < len(bp) else 1
    return 0


def validate_keyring_schema(data: dict) -> dict:
    if not isinstance(data, dict):
        raise ValueError("keyring root must be a JSON object")
    if data.get("schema_version") != 1 or data.get("format") != "minisign":
        raise ValueError("unsupported keyring schema_version or format")
    keys = data.get("keys")
    if not isinstance(keys, list) or not keys:
        raise ValueError("keyring 'keys' must be a non-empty array")
    by_id = {}
    for entry in keys:
        if not isinstance(entry, dict):
            raise ValueError("key entry must be an object")
        kid = str(entry.get("key_id", "")).strip()
        pub = str(entry.get("public_key", "")).strip()
        status = str(entry.get("status", "")).strip()
        vfrom = entry.get("valid_from_tag")
        if not kid or not pub:
            raise ValueError("key entry missing key_id or public_key")
        if kid in by_id:
            raise ValueError(f"duplicate key_id in keyring: {kid}")
        if status not in ("active", "retired", "revoked"):
            raise ValueError(f"invalid status {status!r} on key {kid}")
        if not isinstance(vfrom, str) or not vfrom.strip():
            raise ValueError(f"missing valid_from_tag on key {kid}")
        parse_semver(vfrom)
        cutoff = entry.get("compromise_cutoff_tag")
        if cutoff is not None:
            if not isinstance(cutoff, str) or not cutoff.strip():
                raise ValueError(f"invalid compromise_cutoff_tag on key {kid}")
            parse_semver(cutoff)
            if status == "active":
                raise ValueError(f"active key {kid} cannot specify compromise_cutoff_tag")
        if status == "active" and entry.get("successor_key_id") is not None:
            raise ValueError(f"active key {kid} cannot specify successor_key_id")
        by_id[kid] = entry

    for kid, entry in by_id.items():
        status = entry["status"].strip()
        succ_id = entry.get("successor_key_id")
        if status == "retired" and not succ_id:
            raise ValueError(f"retired key {kid} must specify successor_key_id")
        if succ_id is not None:
            if succ_id not in by_id or succ_id == kid:
                raise ValueError(f"key {kid} references unknown/self successor_key_id {succ_id!r}")
            succ = by_id[succ_id]
            if cmp_semver(entry["valid_from_tag"], succ["valid_from_tag"]) >= 0:
                raise ValueError(
                    f"key {kid} valid_from_tag ({entry['valid_from_tag']}) must precede "
                    f"successor {succ_id} valid_from_tag ({succ['valid_from_tag']})"
                )
    return by_id


def check_entry_tag_eligibility(entry: dict, by_id: dict, target_tag: str) -> tuple[bool, str]:
    kid = entry["key_id"].strip()
    status = entry["status"].strip()
    if status == "revoked":
        return (False, f"artifact signed by REVOKED key {kid}")

    cutoff = entry.get("compromise_cutoff_tag")
    if cutoff is not None:
        if status == "active":
            return (False, f"active key {kid} has invalid compromise_cutoff_tag")
        if cmp_semver(target_tag, cutoff) > 0:
            return (
                False,
                f"tag {target_tag} exceeds compromise_cutoff_tag {cutoff} for key {kid}",
            )

    vfrom = entry["valid_from_tag"].strip()
    if cmp_semver(target_tag, vfrom) < 0:
        return (
            False,
            f"tag {target_tag} precedes valid_from_tag {vfrom} for key {kid}",
        )

    succ_id = entry.get("successor_key_id")
    if status == "retired" or succ_id is not None:
        succ = by_id.get(succ_id)
        if succ is None:
            return (False, f"retired key {kid} missing successor {succ_id!r}")
        succ_from = succ["valid_from_tag"].strip()
        if cmp_semver(target_tag, succ_from) >= 0:
            return (
                False,
                f"tag {target_tag} is at/after successor {succ_id} valid_from_tag {succ_from} for retired key {kid}",
            )

    return (True, f"{kid} ({status})")


def verify_minisign_with_keyring(
    keyring_data: dict,
    target_tag: str,
    sums_path: str,
    sig_path: str,
    sig_checker=None,
) -> tuple[bool, str]:
    try:
        parse_semver(target_tag)
        by_id = validate_keyring_schema(keyring_data)
    except ValueError as exc:
        return (False, str(exc))

    if sig_checker is None:
        def default_checker(pub_key: str) -> bool:
            r = subprocess.run(
                ["minisign", "-Vm", sums_path, "-H", "-P", pub_key, "-x", sig_path],
                capture_output=True,
                text=True,
            )
            return r.returncode == 0
        sig_checker = default_checker

    rejection_reasons = []
    for entry in keyring_data["keys"]:
        pub = entry["public_key"].strip()
        if sig_checker(pub):
            ok, msg = check_entry_tag_eligibility(entry, by_id, target_tag)
            if not ok:
                return (False, msg)
            return (True, msg)
    if rejection_reasons:
        return (False, "; ".join(rejection_reasons))
    return (False, "offline Minisign signature verification failed against keyring.json")


def run_self_tests() -> int:
    # 1. SemVer 2.0.0 §11 ordering tests
    assert cmp_semver("v1.0.0-alpha", "v1.0.0-alpha.1") < 0
    assert cmp_semver("v1.0.0-alpha.1", "v1.0.0-alpha.beta") < 0
    assert cmp_semver("v1.0.0-beta.2", "v1.0.0-beta.11") < 0
    assert cmp_semver("v1.0.0-rc.1", "v1.0.0") < 0
    assert cmp_semver("v2.4.0", "2.4.0") == 0
    assert cmp_semver("v2.5.0", "v2.4.9") > 0

    def run_policy_matrix(pub1: str, pub2: str, pub3: str, checker_for):
        kr = {
            "schema_version": 1,
            "format": "minisign",
            "keys": [
                {
                    "generation": 1,
                    "key_id": "K1_RETIRED",
                    "algorithm": "Ed",
                    "public_key": pub1,
                    "status": "retired",
                    "valid_from_tag": "v0.1.0",
                    "compromise_cutoff_tag": "v1.5.0",
                    "successor_key_id": "K2_ACTIVE",
                },
                {
                    "generation": 2,
                    "key_id": "K2_ACTIVE",
                    "algorithm": "Ed",
                    "public_key": pub2,
                    "status": "active",
                    "valid_from_tag": "v2.0.0",
                    "compromise_cutoff_tag": None,
                    "successor_key_id": None,
                },
                {
                    "generation": 3,
                    "key_id": "K3_REVOKED",
                    "algorithm": "Ed",
                    "public_key": pub3,
                    "status": "revoked",
                    "valid_from_tag": "v0.1.0",
                    "compromise_cutoff_tag": "v0.5.0",
                    "successor_key_id": None,
                },
            ],
        }
        # Active key: valid >= v2.0.0, rejected < v2.0.0
        ok, _ = verify_minisign_with_keyring(kr, "v2.4.0", "", "", checker_for(pub2))
        assert ok, "active key must pass at v2.4.0"
        ok, msg = verify_minisign_with_keyring(kr, "v1.9.9", "", "", checker_for(pub2))
        assert not ok and "precedes valid_from_tag" in msg, f"expected valid_from reject: {msg}"

        # Retired key with compromise_cutoff_tag v1.5.0 and successor v2.0.0:
        # passes at v1.5.0, rejected at v1.6.0 (cutoff), rejected at v2.0.0 (successor), rejected at v0.0.9 (before valid_from)
        ok, _ = verify_minisign_with_keyring(kr, "v1.5.0", "", "", checker_for(pub1))
        assert ok, "retired key must pass at cutoff v1.5.0"
        ok, msg = verify_minisign_with_keyring(kr, "v1.6.0", "", "", checker_for(pub1))
        assert not ok and "compromise_cutoff_tag" in msg, f"expected cutoff reject: {msg}"
        kr_no_cutoff = json.loads(json.dumps(kr))
        kr_no_cutoff["keys"][0]["compromise_cutoff_tag"] = None
        ok, _ = verify_minisign_with_keyring(kr_no_cutoff, "v1.9.9", "", "", checker_for(pub1))
        assert ok, "retired key without cutoff must pass before successor.valid_from_tag"
        ok, msg = verify_minisign_with_keyring(kr_no_cutoff, "v2.0.0", "", "", checker_for(pub1))
        assert not ok and "successor" in msg, f"expected successor boundary reject: {msg}"

        # Revoked key: unconditionally rejected even at v0.2.0 (< compromise_cutoff_tag)!
        ok, msg = verify_minisign_with_keyring(kr, "v0.2.0", "", "", checker_for(pub3))
        assert not ok and "REVOKED" in msg, f"expected unconditional revoked reject: {msg}"

        # Active key with compromise_cutoff_tag -> invalid keyring schema rejected!
        kr_bad = json.loads(json.dumps(kr))
        kr_bad["keys"][1]["compromise_cutoff_tag"] = "v2.5.0"
        ok, msg = verify_minisign_with_keyring(kr_bad, "v2.1.0", "", "", checker_for(pub2))
        assert not ok and "cannot specify compromise_cutoff_tag" in msg, f"expected active cutoff schema reject: {msg}"

    # Run deterministic mock policy matrix
    run_policy_matrix("PUB_1", "PUB_2", "PUB_3", lambda expected: (lambda got: got == expected))

    # When `minisign` binary is installed, also run real Ed25519 cryptographic keygen + sign + verify!
    if shutil.which("minisign"):
        with tempfile.TemporaryDirectory(prefix="tmz_keyring_test_") as td:
            pubs = []
            secs = []
            for idx in range(3):
                p_file = os.path.join(td, f"k{idx}.pub")
                s_file = os.path.join(td, f"k{idx}.key")
                subprocess.run(
                    ["minisign", "-G", "-f", "-W", "-p", p_file, "-s", s_file],
                    check=True,
                    capture_output=True,
                )
                with open(p_file, "r", encoding="utf-8") as fh:
                    lines = [ln.strip() for ln in fh.read().splitlines() if ln.strip()]
                    pubs.append(lines[-1])
                secs.append(s_file)

            sums = os.path.join(td, "SHA256SUMS")
            with open(sums, "w", encoding="utf-8") as fh:
                fh.write("0" * 64 + "  temzunari-test.tar.zst\n")

            def real_checker_for(target_pub: str):
                idx = pubs.index(target_pub)
                sig = os.path.join(td, f"sig_{idx}.minisig")
                subprocess.run(
                    ["minisign", "-S", "-H", "-s", secs[idx], "-m", sums, "-x", sig],
                    check=True,
                    capture_output=True,
                )
                def _chk(candidate_pub: str) -> bool:
                    r = subprocess.run(
                        ["minisign", "-Vm", sums, "-H", "-P", candidate_pub, "-x", sig],
                        capture_output=True,
                        text=True,
                    )
                    return r.returncode == 0
                return _chk

            run_policy_matrix(pubs[0], pubs[1], pubs[2], real_checker_for)

    sys.stderr.write("  [OK] verify-minisign-keyring.py self-tests passed\n")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description="Verify Minisign signature against Temzunari keyring.json tag boundaries.")
    ap.add_argument("--self-test", action="store_true", help="Run built-in policy & cryptographic unit tests")
    ap.add_argument("--keyring", help="Path to keys/minisign/keyring.json")
    ap.add_argument("--tag", help="Target release/bootstrap SemVer tag (e.g. v2.4.0)")
    ap.add_argument("--sums", help="Path to SHA256SUMS")
    ap.add_argument("--sig", help="Path to SHA256SUMS.minisig")
    args = ap.parse_args()

    if args.self_test:
        return run_self_tests()

    if not (args.keyring and args.tag and args.sums and args.sig):
        ap.error("--keyring, --tag, --sums, and --sig are required unless --self-test is set")

    with open(args.keyring, "r", encoding="utf-8") as fh:
        keyring_data = json.load(fh)

    ok, msg = verify_minisign_with_keyring(keyring_data, args.tag, args.sums, args.sig)
    if not ok:
        sys.stderr.write(f"error: {msg}\n")
        return 1
    sys.stderr.write(f"  [OK] Offline Minisign signature verified by key {msg} for tag {args.tag}\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
