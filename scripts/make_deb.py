#!/usr/bin/env python3
"""Build a minimal Debian package (.deb) without dpkg-deb.

Usage: python3 scripts/make_deb.py <stage_root> <output.deb>
  stage_root/  contains the package payload as it should appear under /
               plus DEBIAN/control.
The archive uses the standard ar container: debian-binary, control.tar.gz,
data.tar.gz (all members 4-byte... actually 2-byte aligned, ustar format).
"""
import io
import os
import sys
import tarfile
import time


def tar_gz(src_dir, out_path, prefix=""):
    """Create a gzip-compressed tar of src_dir contents (relative names)."""
    entries = []
    for dp, dn, fn in os.walk(src_dir):
        dn.sort()
        fn.sort()
        for name in fn:
            full = os.path.join(dp, name)
            rel = os.path.relpath(full, src_dir).replace(os.sep, "/")
            entries.append((rel, full))
    entries.sort(key=lambda x: x[0])
    with tarfile.open(out_path, "w:gz", format=tarfile.GNU_FORMAT) as tf:
        for rel, full in entries:
            st = os.stat(full)
            ti = tarfile.TarInfo(rel)
            ti.size = st.st_size
            ti.mtime = int(st.st_mtime)
            ti.mode = 0o755 if (rel.startswith('usr/bin/') or (st.st_mode & 0o111)) else 0o644
            ti.uid = 0
            ti.gid = 0
            ti.uname = "root"
            ti.gname = "root"
            with open(full, "rb") as fh:
                tf.addfile(ti, fh)
    return entries


def ar_member(name, data, mtime):
    header = "%-16s%-12d%-6d%-6d%-8s%-10d`\n" % (name, mtime, 0, 0, "100644", len(data))
    out = header.encode("ascii")
    out += data
    if len(data) % 2:
        out += b"\n"
    return out


def main():
    if len(sys.argv) != 3:
        print(__doc__)
        return 2
    stage, out = sys.argv[1], sys.argv[2]
    debian = os.path.join(stage, "DEBIAN")
    if not os.path.isdir(debian):
        raise SystemExit("missing DEBIAN directory in stage root")
    tmp = out + ".parts"
    os.makedirs(tmp, exist_ok=True)
    ctrl_name = os.path.join(tmp, "control.tar.gz")
    data_name = os.path.join(tmp, "data.tar.gz")

    # control.tar.gz
    with tarfile.open(ctrl_name, "w:gz", format=tarfile.GNU_FORMAT) as tf:
        for name in sorted(os.listdir(debian)):
            full = os.path.join(debian, name)
            if not os.path.isfile(full):
                continue
            st = os.stat(full)
            ti = tarfile.TarInfo("./" + name)
            ti.size = st.st_size
            ti.mtime = int(st.st_mtime)
            ti.mode = 0o644
            ti.uid = 0
            ti.gid = 0
            ti.uname = "root"
            ti.gname = "root"
            with open(full, "rb") as fh:
                tf.addfile(ti, fh)

    # data.tar.gz: only payload directories (skip DEBIAN)
    payload = os.path.join(tmp, "payload")
    if os.path.exists(payload):
        import shutil
        shutil.rmtree(payload)
    os.makedirs(payload)
    for name in os.listdir(stage):
        if name == "DEBIAN":
            continue
        src = os.path.join(stage, name)
        dst = os.path.join(payload, name)
        if os.path.isdir(src):
            import shutil
            shutil.copytree(src, dst)
        else:
            import shutil
            shutil.copy2(src, dst)
    tar_gz(payload, data_name)

    mtime = int(time.time())
    with open(out, "wb") as f:
        f.write(b"!<arch>\n")
        f.write(ar_member("debian-binary", b"2.0\n", mtime))
        f.write(ar_member("control.tar.gz", open(ctrl_name, "rb").read(), mtime))
        f.write(ar_member("data.tar.gz", open(data_name, "rb").read(), mtime))
    import shutil
    shutil.rmtree(tmp, ignore_errors=True)
    print("built", out, os.path.getsize(out), "bytes")
    return 0


if __name__ == "__main__":
    sys.exit(main())
