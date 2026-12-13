"""Shared digest-checked build inputs and deterministic analyzer archives."""
import gzip
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import zipfile

from verify_release import digest_file


def fetch(cache, url, sha):
    path = cache / url.rsplit("/", 1)[-1]
    if not path.exists():
        cache.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=cache) as tmp:
            data = Path(tmp) / "asset"
            subprocess.run(["curl", "-fsSL", "--retry", "3", "-o", data, url], check=True)
            if digest_file(data) != sha:
                raise ValueError(f"Bad download digest for {path.name}")
            data.replace(path)
    if digest_file(path) != sha:
        raise ValueError(f"Bad cached digest for {path.name}")
    return path


def archive(path, folder, files):
    if path.suffix == ".zip":
        with zipfile.ZipFile(path, "w") as z:
            for name in files:
                with (folder / name).open("rb") as src:
                    item = zipfile.ZipInfo(name)
                    item.compress_type = zipfile.ZIP_DEFLATED
                    item.file_size = os.fstat(src.fileno()).st_size
                    with z.open(item, "w") as dest:
                        shutil.copyfileobj(src, dest)
    else:
        with gzip.GzipFile(str(path), "wb", compresslevel=3, mtime=0) as gz, tarfile.open(
            fileobj=gz, mode="w"
        ) as tar:
            for name in files:
                info = tarfile.TarInfo(name)
                info.mode = 0o755 if (folder / name).stat().st_mode & 0o111 else 0o644
                info.size = (folder / name).stat().st_size
                with (folder / name).open("rb") as src:
                    tar.addfile(info, src)
