"""Pack the three offline Linux smoke binaries. See scripts/test-linux.sh."""
import argparse
import gzip
import hashlib
from pathlib import Path
import stat
import struct


def elf(path):
    data = path.read_bytes()
    if len(data) < 64 or data[:7] != b"\x7fELF\x02\x01\x01":
        raise ValueError(f"{path}: expected a little-endian 64-bit ELF")
    kind, machine = struct.unpack_from("<HH", data, 16)
    arch = {62: "amd64", 183: "arm64"}.get(machine)
    if not arch or kind not in (2, 3):
        raise ValueError(f"{path}: unsupported architecture or file type")
    offset, = struct.unpack_from("<Q", data, 32)
    size, count = struct.unpack_from("<HH", data, 54)
    if not count or size != 56 or offset + size*count > len(data):
        raise ValueError(f"{path}: invalid ELF program table")
    for i in range(count):
        ptype, = struct.unpack_from("<I", data, offset + size*i)
        if ptype == 3:  # PT_INTERP
            raise ValueError(f"{path}: dynamically linked; use CGO_ENABLED=0")
    return arch, data


def archive(out, binaries):
    serial = 0

    def put(name, mode, content=b"", dev=(0, 0)):
        nonlocal serial
        serial += 1
        path = name.encode("ascii") + b"\0"
        fields = (
            serial, mode, 0, 0, 2 if stat.S_ISDIR(mode) else 1, 0,
            len(content), 0, 0, *dev, len(path), 0,
        )
        header = b"070701" + b"".join(b"%08x" % f for f in fields)
        assert len(header) == 110
        out.write(header + path)
        out.write(b"\0" * (-(110 + len(path)) % 4))
        out.write(content)
        out.write(b"\0" * (-len(content) % 4))

    for directory in ("bin", "dev", "proc", "sys", "tmp", "data"):
        put(directory, stat.S_IFDIR | 0o755)
    put("dev/console", stat.S_IFCHR | 0o600, dev=(5, 1))
    put("dev/null", stat.S_IFCHR | 0o666, dev=(1, 3))
    put("dev/urandom", stat.S_IFCHR | 0o666, dev=(1, 9))
    put(".forgepilot-vm", stat.S_IFREG | 0o400, b"forgepilot-smoke-v1")
    for name, data in binaries:
        put(name, stat.S_IFREG | 0o755, data)
    put("TRAILER!!!", 0)
    out.write(b"\0" * (-out.tell() % 512))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("init", "control", "runner", "output"):
        parser.add_argument(name, type=Path)
    args = parser.parse_args()
    inputs = (args.init, args.control, args.runner)
    if any(p.resolve() == args.output.resolve() for p in inputs):
        parser.error("output must be distinct from inputs")
    payloads = [elf(p) for p in inputs]
    arches = {a for a, _ in payloads}
    if len(arches) != 1:
        parser.error("init, control, and runner must target the same architecture")
    binaries = zip(("init", "bin/forgepilot", "bin/forgepilot-runner"),
                   (data for _, data in payloads))
    with args.output.open("xb") as file:
        with gzip.GzipFile(filename="", mode="wb", fileobj=file,
                           compresslevel=5, mtime=0) as out:
            archive(out, binaries)
    print(f"{args.output} linux/{arches.pop()} bytes={args.output.stat().st_size}"
          f" sha256={hashlib.sha256(args.output.read_bytes()).hexdigest()}")


if __name__ == "__main__":
    main()
