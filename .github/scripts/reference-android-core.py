"""Read public APK build metadata; don't load or execute any APK code."""
import re
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path

MODULES = (
    "github.com/xtls/xray-core", "github.com/happ-proxy/xray-core",
    "github.com/xtls/libxray", "github.com/happ-proxy/libxray",
)
MODULE_LINE = re.compile(r"^\s*(?:dep|mod|path|=>)\s+(\S+)(?:\s+(\S+))?", re.I)
CONVENTIONAL_VERSION = re.compile(r"[a-zA-Z0-9.+-]{1,100}")


def scan(apk):
    with zipfile.ZipFile(apk) as archive, tempfile.TemporaryDirectory() as work:
        libraries = [entry for entry in archive.infolist()
                     if re.fullmatch(r"lib/arm64-v8a/[A-Za-z0-9_.-]+\.so", entry.filename)
                     and 0 < entry.file_size <= (80 << 20)]
        for entry in libraries:
            name = Path(entry.filename).name
            if re.search(r"tun|socks|xray|vpn|gojni", name, re.I):
                print(f"Android networking library: {name}")
            data = archive.read(entry)
            if not data.startswith(b"\x7fELF"):
                continue
            # go version merely reads the build information out of ELF.
            local = Path(work) / "library"
            local.write_bytes(data)
            info = subprocess.run(["go", "version", "-m", str(local)], capture_output=True,
                                  text=True, errors="replace", timeout=10, check=False).stdout
            found = False
            for line in info.splitlines():
                match = MODULE_LINE.match(line)
                if match and match[1].lower() in MODULES:
                    version = match[2] or "unknown"
                    if CONVENTIONAL_VERSION.fullmatch(version):
                        print(f"{name} {match[1].lower()} {version}")
                        found = True
            if not found and any(module.encode() in data.lower() for module in MODULES):
                print(f"{name} contains Xray module paths; no readable module version")
        print(f"Inspected {len(libraries)} arm64 shared libraries")


if __name__ == "__main__":
    scan(sys.argv[1])
